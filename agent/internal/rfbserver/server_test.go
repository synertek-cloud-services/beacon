package rfbserver

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/synertek-cloud-services/beacon/agent/internal/rfb"
)

// pipeConn adapts a pair of unidirectional io.Pipe halves into a single
// io.ReadWriter, standing in for the real net/websocket transport.
type pipeConn struct {
	io.Reader
	io.Writer
}

// fakeCapturer returns a deterministic synthetic buffer instead of real
// GDI output -- byte i of the (assumed-32bpp) framebuffer is byte(i%256).
// Records the last PixelFormat it was asked to capture in, so tests can
// confirm Serve actually honors a client's SetPixelFormat.
type fakeCapturer struct {
	w, h     uint16
	lastPF   rfb.PixelFormat
	captures int
}

func (f *fakeCapturer) Size() (uint16, uint16) { return f.w, f.h }

func (f *fakeCapturer) Capture(pf rfb.PixelFormat) (rfb.Rectangle, error) {
	f.lastPF = pf
	f.captures++
	n := int(f.w) * int(f.h) * 4
	buf := make([]byte, n)
	for i := range buf {
		buf[i] = byte(i % 256)
	}
	return rfb.Rectangle{X: 0, Y: 0, W: f.w, H: f.h, Pixels: buf}, nil
}

type recordedKeyEvent struct {
	down   bool
	keysym uint32
}
type recordedPointerEvent struct {
	mask uint8
	x, y uint16
}

// fakeInjector is safe for concurrent access: with Serve's capture work now
// running on its own goroutine (see server.go), a test can legitimately
// want to inspect recorded events while Serve's read-loop goroutine is
// still concurrently writing to them (TestInputProcessedWhileCaptureBlocked
// does exactly this, deliberately, to prove input isn't stuck behind an
// in-flight capture) -- that requires real synchronization, not just the
// happens-before chain a full request/response round trip already
// provides for the other tests here.
type fakeInjector struct {
	mu       sync.Mutex
	keys     []recordedKeyEvent
	pointers []recordedPointerEvent
	pastes   []string
}

func (f *fakeInjector) KeyEvent(down bool, keysym uint32) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.keys = append(f.keys, recordedKeyEvent{down, keysym})
	return nil
}
func (f *fakeInjector) PointerEvent(mask uint8, x, y uint16) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pointers = append(f.pointers, recordedPointerEvent{mask, x, y})
	return nil
}
func (f *fakeInjector) PasteText(text string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pastes = append(f.pastes, text)
	return nil
}

// Keys, Pointers, and Pastes return snapshots under lock -- the safe way to
// inspect recorded events from a test goroutine that isn't otherwise
// synchronized with Serve's own goroutines via a channel/pipe happens-before
// edge.
func (f *fakeInjector) Keys() []recordedKeyEvent {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]recordedKeyEvent(nil), f.keys...)
}
func (f *fakeInjector) Pointers() []recordedPointerEvent {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]recordedPointerEvent(nil), f.pointers...)
}
func (f *fakeInjector) Pastes() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.pastes...)
}

// testHarness wires a Serve() goroutine to a synchronous client-side driver
// over an in-memory pipe pair, matching Serve's exact read/write ordering
// so neither side deadlocks.
type testHarness struct {
	t        *testing.T
	client   pipeConn
	cap      *fakeCapturer
	inj      *fakeInjector
	serveErr chan error
}

func newTestHarness(t *testing.T, w, h uint16) *testHarness {
	t.Helper()
	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()

	serverSide := pipeConn{Reader: c2sR, Writer: s2cW}
	clientSide := pipeConn{Reader: s2cR, Writer: c2sW}

	h1 := &testHarness{
		t:        t,
		client:   clientSide,
		cap:      &fakeCapturer{w: w, h: h},
		inj:      &fakeInjector{},
		serveErr: make(chan error, 1),
	}

	go func() {
		h1.serveErr <- Serve(serverSide, h1.cap, h1.inj, nil)
	}()

	h1.clientHandshake()
	return h1
}

// clientHandshake drives the client side of the RFB handshake, matching
// exactly the sequence Serve performs server-side.
func (h *testHarness) clientHandshake() {
	h.t.Helper()
	doClientHandshake(h.t, h.client)
}

// doClientHandshake is the free-function form, reused directly by tests
// that don't go through the fakeCapturer-based testHarness (e.g. tests
// exercising a different Capturer implementation).
func doClientHandshake(t *testing.T, client io.ReadWriter) {
	t.Helper()

	if _, err := rfb.ReadProtocolVersion(client); err != nil {
		t.Fatalf("client: read protocol version: %v", err)
	}
	if err := rfb.WriteProtocolVersion(client); err != nil {
		t.Fatalf("client: write protocol version: %v", err)
	}

	// Read security type list: count(1) + types(count).
	var countB [1]byte
	if _, err := io.ReadFull(client, countB[:]); err != nil {
		t.Fatalf("client: read security count: %v", err)
	}
	types := make([]byte, countB[0])
	if _, err := io.ReadFull(client, types); err != nil {
		t.Fatalf("client: read security types: %v", err)
	}
	if _, err := client.Write([]byte{types[0]}); err != nil {
		t.Fatalf("client: write security choice: %v", err)
	}

	var result [4]byte
	if _, err := io.ReadFull(client, result[:]); err != nil {
		t.Fatalf("client: read security result: %v", err)
	}
	if binary.BigEndian.Uint32(result[:]) != 0 {
		t.Fatalf("client: security handshake failed")
	}

	if _, err := client.Write([]byte{1}); err != nil { // ClientInit, shared=1
		t.Fatalf("client: write client init: %v", err)
	}

	// ServerInit: width(2) height(2) PixelFormat(16) name-len(4) name(...)
	var hdr [20]byte
	if _, err := io.ReadFull(client, hdr[:]); err != nil {
		t.Fatalf("client: read server init header: %v", err)
	}
	var nameLen [4]byte
	if _, err := io.ReadFull(client, nameLen[:]); err != nil {
		t.Fatalf("client: read server init name length: %v", err)
	}
	name := make([]byte, binary.BigEndian.Uint32(nameLen[:]))
	if _, err := io.ReadFull(client, name); err != nil {
		t.Fatalf("client: read server init name: %v", err)
	}
}

func (h *testHarness) sendSetPixelFormat(pf rfb.PixelFormat) {
	h.t.Helper()
	var buf bytes.Buffer
	buf.WriteByte(0) // SetPixelFormat message type
	buf.Write([]byte{0, 0, 0})
	enc := pf.Encode()
	buf.Write(enc[:])
	if _, err := h.client.Write(buf.Bytes()); err != nil {
		h.t.Fatalf("client: send SetPixelFormat: %v", err)
	}
}

func (h *testHarness) requestUpdate() []rfb.Rectangle {
	h.t.Helper()
	var buf bytes.Buffer
	buf.WriteByte(3) // FramebufferUpdateRequest
	buf.WriteByte(0) // non-incremental
	for _, v := range []uint16{0, 0, 0, 0} {
		var b [2]byte
		binary.BigEndian.PutUint16(b[:], v)
		buf.Write(b[:])
	}
	if _, err := h.client.Write(buf.Bytes()); err != nil {
		h.t.Fatalf("client: send FramebufferUpdateRequest: %v", err)
	}
	return h.readFramebufferUpdate()
}

func (h *testHarness) readFramebufferUpdate() []rfb.Rectangle {
	h.t.Helper()
	var hdr [4]byte
	if _, err := io.ReadFull(h.client, hdr[:]); err != nil {
		h.t.Fatalf("client: read FramebufferUpdate header: %v", err)
	}
	if hdr[0] != 0 {
		h.t.Fatalf("client: expected FramebufferUpdate (type 0), got %d", hdr[0])
	}
	n := binary.BigEndian.Uint16(hdr[2:4])
	rects := make([]rfb.Rectangle, n)
	for i := range rects {
		var rb [12]byte
		if _, err := io.ReadFull(h.client, rb[:]); err != nil {
			h.t.Fatalf("client: read rect header %d: %v", i, err)
		}
		x := binary.BigEndian.Uint16(rb[0:2])
		y := binary.BigEndian.Uint16(rb[2:4])
		w := binary.BigEndian.Uint16(rb[4:6])
		ht := binary.BigEndian.Uint16(rb[6:8])
		enc := int32(binary.BigEndian.Uint32(rb[8:12]))
		if enc != rfb.EncodingRaw {
			h.t.Fatalf("client: rect %d: unexpected encoding %d", i, enc)
		}
		pixels := make([]byte, int(w)*int(ht)*4) // assumes 32bpp, true for these tests
		if _, err := io.ReadFull(h.client, pixels); err != nil {
			h.t.Fatalf("client: read rect %d pixels: %v", i, err)
		}
		rects[i] = rfb.Rectangle{X: x, Y: y, W: w, H: ht, Pixels: pixels}
	}
	return rects
}

func (h *testHarness) sendKeyEvent(down bool, keysym uint32) {
	h.t.Helper()
	sendKeyEvent(h.t, h.client, down, keysym)
}

func (h *testHarness) sendPointerEvent(mask uint8, x, y uint16) {
	h.t.Helper()
	sendPointerEvent(h.t, h.client, mask, x, y)
}

func (h *testHarness) sendClientCutText(text string) {
	h.t.Helper()
	sendClientCutText(h.t, h.client, text)
}

// sendKeyEvent/sendPointerEvent are free functions (not just testHarness
// methods) so a test that needs a custom Injector -- which newTestHarness
// doesn't support, it always builds its own fakeInjector -- can still send
// real wire-format input messages, the same precedent already established
// by sendFramebufferUpdateRequest below for a custom Capturer.
func sendKeyEvent(t *testing.T, client io.Writer, down bool, keysym uint32) {
	t.Helper()
	var buf bytes.Buffer
	buf.WriteByte(4)
	if down {
		buf.WriteByte(1)
	} else {
		buf.WriteByte(0)
	}
	buf.Write([]byte{0, 0})
	var ks [4]byte
	binary.BigEndian.PutUint32(ks[:], keysym)
	buf.Write(ks[:])
	if _, err := client.Write(buf.Bytes()); err != nil {
		t.Fatalf("client: send KeyEvent: %v", err)
	}
}

func sendPointerEvent(t *testing.T, client io.Writer, mask uint8, x, y uint16) {
	t.Helper()
	var buf bytes.Buffer
	buf.WriteByte(5)
	buf.WriteByte(mask)
	for _, v := range []uint16{x, y} {
		var b [2]byte
		binary.BigEndian.PutUint16(b[:], v)
		buf.Write(b[:])
	}
	if _, err := client.Write(buf.Bytes()); err != nil {
		t.Fatalf("client: send PointerEvent: %v", err)
	}
}

// sendClientCutText writes a real wire-format ClientCutText message (RFC
// 6143 §7.5.6) -- what noVNC's real clipboardPasteFrom() sends, and what
// TestClientCutTextReachesInjector proves the server actually acts on now,
// instead of the "// silently dropped" no-op found live on a real device.
func sendClientCutText(t *testing.T, client io.Writer, text string) {
	t.Helper()
	var buf bytes.Buffer
	buf.WriteByte(6)
	buf.Write([]byte{0, 0, 0}) // 3 bytes padding
	var length [4]byte
	binary.BigEndian.PutUint32(length[:], uint32(len(text)))
	buf.Write(length[:])
	buf.WriteString(text)
	if _, err := client.Write(buf.Bytes()); err != nil {
		t.Fatalf("client: send ClientCutText: %v", err)
	}
}

// waitFor polls condition every 10ms until it returns true or timeout
// elapses, failing the test in the latter case. Needed for any assertion
// on runInjectionLoop's work: that goroutine runs entirely independently
// of both the read loop and the capture goroutine, so (unlike before this
// package's goroutine restructuring) sending an input message and then
// round-tripping a FramebufferUpdateRequest no longer guarantees the
// injection goroutine has caught up -- capture and injection have no
// ordering relationship to each other, only to the read loop that feeds
// each of them in order.
func waitFor(t *testing.T, timeout time.Duration, condition func() bool, msg string) {
	t.Helper()
	deadline := time.After(timeout)
	for {
		if condition() {
			return
		}
		select {
		case <-deadline:
			t.Fatal(msg)
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func (h *testHarness) closeAndWaitClean() {
	h.t.Helper()
	if closer, ok := h.client.Writer.(io.Closer); ok {
		closer.Close()
	}
	select {
	case err := <-h.serveErr:
		if err != nil {
			h.t.Fatalf("Serve returned error on clean disconnect: %v", err)
		}
	case <-time.After(2 * time.Second):
		h.t.Fatal("Serve did not return after client disconnect")
	}
}

func TestHandshakeAndFramebufferUpdate(t *testing.T) {
	h := newTestHarness(t, 4, 3) // 4x3 fits in a single band (< bandHeight)
	rects := h.requestUpdate()

	if len(rects) != 1 {
		t.Fatalf("rect count = %d, want 1 (frame shorter than bandHeight)", len(rects))
	}
	r := rects[0]
	if r.X != 0 || r.Y != 0 || r.W != 4 || r.H != 3 {
		t.Fatalf("rect dims = %+v, want {0 0 4 3 ...}", struct{ X, Y, W, H uint16 }{r.X, r.Y, r.W, r.H})
	}
	want := make([]byte, 4*3*4)
	for i := range want {
		want[i] = byte(i % 256)
	}
	if !bytes.Equal(r.Pixels, want) {
		t.Fatalf("pixel data mismatch")
	}
	if h.cap.captures != 1 {
		t.Fatalf("captures = %d, want 1", h.cap.captures)
	}

	h.closeAndWaitClean()
}

func TestFramebufferUpdateChunksIntoBands(t *testing.T) {
	// 300 rows should split into bands of 128, 128, 44 given bandHeight=128.
	h := newTestHarness(t, 2, 300)
	rects := h.requestUpdate()

	if len(rects) != 3 {
		t.Fatalf("rect count = %d, want 3", len(rects))
	}
	wantHeights := []uint16{128, 128, 44}
	wantY := []uint16{0, 128, 256}
	var reassembled []byte
	for i, r := range rects {
		if r.H != wantHeights[i] {
			t.Fatalf("rect %d height = %d, want %d", i, r.H, wantHeights[i])
		}
		if r.Y != wantY[i] {
			t.Fatalf("rect %d Y = %d, want %d", i, r.Y, wantY[i])
		}
		if r.W != 2 {
			t.Fatalf("rect %d width = %d, want 2", i, r.W)
		}
		reassembled = append(reassembled, r.Pixels...)
	}
	want := make([]byte, 2*300*4)
	for i := range want {
		want[i] = byte(i % 256)
	}
	if !bytes.Equal(reassembled, want) {
		t.Fatalf("reassembled pixel data does not match original buffer")
	}

	h.closeAndWaitClean()
}

func TestSetPixelFormatIsHonored(t *testing.T) {
	h := newTestHarness(t, 4, 3)

	custom := rfb.PixelFormat{
		BitsPerPixel: 16, Depth: 16, BigEndian: false, TrueColor: true,
		RedMax: 31, GreenMax: 63, BlueMax: 31,
		RedShift: 11, GreenShift: 5, BlueShift: 0,
	}
	h.sendSetPixelFormat(custom)

	// Drive one more request/response so the SetPixelFormat message is
	// guaranteed to have been processed before we inspect cap.lastPF --
	// the client and server take turns, so this synchronizes them.
	var buf bytes.Buffer
	buf.WriteByte(3)
	buf.WriteByte(0)
	for _, v := range []uint16{0, 0, 0, 0} {
		var b [2]byte
		binary.BigEndian.PutUint16(b[:], v)
		buf.Write(b[:])
	}
	if _, err := h.client.Write(buf.Bytes()); err != nil {
		t.Fatalf("client: send FramebufferUpdateRequest: %v", err)
	}

	// Read the header only (rects sized for 32bpp assumption don't apply
	// here since format changed to 16bpp) -- just confirm a message
	// arrives and the capturer recorded the new format.
	var hdr [4]byte
	if _, err := io.ReadFull(h.client, hdr[:]); err != nil {
		t.Fatalf("client: read update header: %v", err)
	}
	// Drain the rest of the message (rect headers + 16bpp pixel data) so
	// the pipe doesn't deadlock on close.
	n := binary.BigEndian.Uint16(hdr[2:4])
	for i := uint16(0); i < n; i++ {
		var rb [12]byte
		io.ReadFull(h.client, rb[:])
		w := binary.BigEndian.Uint16(rb[4:6])
		ht := binary.BigEndian.Uint16(rb[6:8])
		io.ReadFull(h.client, make([]byte, int(w)*int(ht)*2)) // 16bpp = 2 bytes/pixel
	}

	if h.cap.lastPF != custom {
		t.Fatalf("capturer's last PixelFormat = %+v, want %+v", h.cap.lastPF, custom)
	}

	h.closeAndWaitClean()
}

func TestInputEventsForwarded(t *testing.T) {
	h := newTestHarness(t, 4, 3)

	h.sendKeyEvent(true, 0xFF0D)
	h.sendKeyEvent(false, 0xFF0D)
	h.sendPointerEvent(0x01, 100, 200)

	// Injection runs on its own dedicated goroutine now -- see waitFor's
	// own doc comment for why a capture round trip can no longer be used
	// to synchronize with it.
	waitFor(t, 2*time.Second, func() bool {
		return len(h.inj.Keys()) >= 2 && len(h.inj.Pointers()) >= 1
	}, "input events were not injected in time")

	keys := h.inj.Keys()
	if len(keys) != 2 {
		t.Fatalf("recorded %d key events, want 2", len(keys))
	}
	if !keys[0].down || keys[0].keysym != 0xFF0D {
		t.Fatalf("key[0] = %+v", keys[0])
	}
	if keys[1].down || keys[1].keysym != 0xFF0D {
		t.Fatalf("key[1] = %+v", keys[1])
	}
	pointers := h.inj.Pointers()
	if len(pointers) != 1 || pointers[0] != (recordedPointerEvent{0x01, 100, 200}) {
		t.Fatalf("pointers = %+v", pointers)
	}

	h.closeAndWaitClean()
}

// TestClientCutTextReachesInjector is the regression test for a real
// production bug: a live device's beacon-screenshare.exe had always
// silently dropped ClientCutText ("Clipboard sync is out of scope for
// v1"), while the dashboard's Paste button had genuinely been sending it
// correctly the whole time -- the wire message reached the agent and was
// discarded, not a client-side bug. Proves the message now actually
// reaches Injector.PasteText with its exact text, and that an empty
// paste (an empty local clipboard) doesn't even queue an injection event.
func TestClientCutTextReachesInjector(t *testing.T) {
	h := newTestHarness(t, 4, 3)

	h.sendClientCutText("hello, remote session")

	waitFor(t, 2*time.Second, func() bool {
		return len(h.inj.Pastes()) >= 1
	}, "ClientCutText was not forwarded to the injector in time")

	pastes := h.inj.Pastes()
	if len(pastes) != 1 || pastes[0] != "hello, remote session" {
		t.Fatalf("pastes = %+v", pastes)
	}

	// A follow-up empty paste must not add a second (no-op) entry -- an
	// empty local clipboard shouldn't type anything, and shouldn't even
	// reach PasteText to distinguish "typed nothing" from "wasn't called".
	h.sendClientCutText("")
	h.sendKeyEvent(true, 0xFF0D) // a real event afterward, to have something to wait on
	waitFor(t, 2*time.Second, func() bool {
		return len(h.inj.Keys()) >= 1
	}, "key event after empty paste was not injected in time")
	if len(h.inj.Pastes()) != 1 {
		t.Fatalf("pastes after empty ClientCutText = %+v, want still just the first one", h.inj.Pastes())
	}

	h.closeAndWaitClean()
}

func TestCleanDisconnectReturnsNilError(t *testing.T) {
	h := newTestHarness(t, 4, 3)
	h.closeAndWaitClean() // asserts Serve returned nil, not just that it returned
}

// blockingCapturer's Capture blocks until the test explicitly releases it,
// letting a test deterministically hold a capture "in flight" for as long
// as needed -- standing in for a real GDI capture taking real time
// (including screencapture's own pacing floor).
type blockingCapturer struct {
	w, h    uint16
	started chan struct{} // closed once Capture is entered
	proceed chan struct{} // closed by the test to let Capture finish
}

func (b *blockingCapturer) Size() (uint16, uint16) { return b.w, b.h }

func (b *blockingCapturer) Capture(pf rfb.PixelFormat) (rfb.Rectangle, error) {
	close(b.started)
	<-b.proceed
	return rfb.Rectangle{X: 0, Y: 0, W: b.w, H: b.h, Pixels: make([]byte, int(b.w)*int(b.h)*4)}, nil
}

// TestInputProcessedWhileCaptureBlocked is the regression test for the
// real-hardware-reported "mouse feels laggy" bug: before Serve split
// capture handling onto its own goroutine, a slow (or paced) Capture()
// call blocked the same loop that reads and injects KeyEvent/PointerEvent
// messages, so any input arriving while a capture was in flight had to
// wait for it to finish before it was even read, let alone injected. This
// proves the opposite: input sent *while* a capture is deliberately held
// open is injected immediately, not after the capture completes.
func TestInputProcessedWhileCaptureBlocked(t *testing.T) {
	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()
	serverSide := pipeConn{Reader: c2sR, Writer: s2cW}
	clientSide := pipeConn{Reader: s2cR, Writer: c2sW}

	cap := &blockingCapturer{w: 4, h: 3, started: make(chan struct{}), proceed: make(chan struct{})}
	inj := &fakeInjector{}

	serveErr := make(chan error, 1)
	go func() { serveErr <- Serve(serverSide, cap, inj, nil) }()

	doClientHandshake(t, clientSide)

	// Trigger a capture and wait for it to actually be in flight (blocked
	// inside Capture(), holding the goroutine that would otherwise be free
	// -- this is exactly the state a real paced/slow GDI capture puts the
	// old single-loop design into).
	sendFramebufferUpdateRequest(t, clientSide)
	select {
	case <-cap.started:
	case <-time.After(2 * time.Second):
		t.Fatal("capture never started")
	}

	// While the capture is still blocked, send a KeyEvent and confirm it's
	// injected without waiting for the capture to finish.
	var keyMsg bytes.Buffer
	keyMsg.WriteByte(4) // KeyEvent
	keyMsg.WriteByte(1) // down
	keyMsg.Write([]byte{0, 0})
	var ks [4]byte
	binary.BigEndian.PutUint32(ks[:], 0x0061) // 'a'
	keyMsg.Write(ks[:])
	if _, err := clientSide.Write(keyMsg.Bytes()); err != nil {
		t.Fatalf("client: send KeyEvent: %v", err)
	}

	waitFor(t, 2*time.Second, func() bool { return len(inj.Keys()) > 0 },
		"KeyEvent was not injected while capture was still blocked -- input is stuck behind capture again")
	keys := inj.Keys()
	if keys[0].keysym != 0x0061 {
		t.Fatalf("injected keysym = %#x, want 0x61", keys[0].keysym)
	}

	// Now release the capture and confirm the update still arrives
	// (proves the goroutine split doesn't drop or hang the response).
	close(cap.proceed)
	rects := readFramebufferUpdateFrom(t, clientSide)
	if len(rects) == 0 {
		t.Fatal("expected at least one rectangle after releasing the blocked capture")
	}

	if closer, ok := clientSide.Writer.(io.Closer); ok {
		closer.Close()
	}
	select {
	case err := <-serveErr:
		if err != nil {
			t.Fatalf("Serve returned error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Serve did not return after client disconnect")
	}
}

// readFramebufferUpdateFrom mirrors testHarness.readFramebufferUpdate but
// as a free function, for tests (like the one above) not built on
// newTestHarness's fakeCapturer-shaped harness.
// sendFramebufferUpdateRequest writes a non-incremental FramebufferUpdateRequest
// for the full (0,0,0,0-encoded -- i.e. server decides the extent) area.
func sendFramebufferUpdateRequest(t *testing.T, client io.Writer) {
	t.Helper()
	var req bytes.Buffer
	req.WriteByte(3) // FramebufferUpdateRequest
	req.WriteByte(0) // non-incremental
	for _, v := range []uint16{0, 0, 0, 0} {
		var b [2]byte
		binary.BigEndian.PutUint16(b[:], v)
		req.Write(b[:])
	}
	if _, err := client.Write(req.Bytes()); err != nil {
		t.Fatalf("client: send FramebufferUpdateRequest: %v", err)
	}
}

func readFramebufferUpdateFrom(t *testing.T, client io.Reader) []rfb.Rectangle {
	t.Helper()
	var hdr [4]byte
	if _, err := io.ReadFull(client, hdr[:]); err != nil {
		t.Fatalf("client: read FramebufferUpdate header: %v", err)
	}
	if hdr[0] != 0 {
		t.Fatalf("client: expected FramebufferUpdate (type 0), got %d", hdr[0])
	}
	n := binary.BigEndian.Uint16(hdr[2:4])
	rects := make([]rfb.Rectangle, n)
	for i := range rects {
		var rb [12]byte
		if _, err := io.ReadFull(client, rb[:]); err != nil {
			t.Fatalf("client: read rect header %d: %v", i, err)
		}
		w := binary.BigEndian.Uint16(rb[4:6])
		h := binary.BigEndian.Uint16(rb[6:8])
		pixels := make([]byte, int(w)*int(h)*4)
		if _, err := io.ReadFull(client, pixels); err != nil {
			t.Fatalf("client: read rect %d pixels: %v", i, err)
		}
		rects[i] = rfb.Rectangle{W: w, H: h, Pixels: pixels}
	}
	return rects
}

// flakyCapturer fails its first N Capture calls, then succeeds -- standing
// in for a real GDI capture failing transiently while a UAC prompt has
// switched the active desktop away from the one beacon-screenshare.exe is
// bound to.
type flakyCapturer struct {
	w, h        uint16
	failCount   int
	failedSoFar int
}

func (f *flakyCapturer) Size() (uint16, uint16) { return f.w, f.h }

func (f *flakyCapturer) Capture(pf rfb.PixelFormat) (rfb.Rectangle, error) {
	if f.failedSoFar < f.failCount {
		f.failedSoFar++
		return rfb.Rectangle{}, errFakeCaptureFailure
	}
	n := int(f.w) * int(f.h) * 4
	return rfb.Rectangle{X: 0, Y: 0, W: f.w, H: f.h, Pixels: make([]byte, n)}, nil
}

var errFakeCaptureFailure = errors.New("fake capture failure (simulated UAC secure-desktop switch)")

// TestCaptureErrorDoesNotKillSession is the regression test for the other
// real-hardware finding: a UAC prompt appearing mid-session (which switches
// the active desktop away from the one beacon-screenshare.exe is bound to)
// used to kill the entire connection, because any Capture() error was
// treated as fatal. Confirms a failed capture now answers with an empty
// update and keeps serving -- the session survives, and a later successful
// capture (the desktop having switched back) still delivers real content.
func TestCaptureErrorDoesNotKillSession(t *testing.T) {
	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()
	serverSide := pipeConn{Reader: c2sR, Writer: s2cW}
	clientSide := pipeConn{Reader: s2cR, Writer: c2sW}

	cap := &flakyCapturer{w: 4, h: 3, failCount: 1}
	inj := &fakeInjector{}

	serveErr := make(chan error, 1)
	go func() { serveErr <- Serve(serverSide, cap, inj, nil) }()

	doClientHandshake(t, clientSide)

	// First request hits the simulated capture failure -- must come back
	// as a valid, empty (zero-rectangle) update, not silence or a closed
	// connection.
	sendFramebufferUpdateRequest(t, clientSide)
	rects := readFramebufferUpdateFrom(t, clientSide)
	if len(rects) != 0 {
		t.Fatalf("expected an empty update after a capture error, got %d rectangles", len(rects))
	}

	// Session must still be alive: a second request should now succeed
	// (the simulated failure only affects the first call) and deliver
	// real content.
	sendFramebufferUpdateRequest(t, clientSide)
	rects = readFramebufferUpdateFrom(t, clientSide)
	if len(rects) == 0 {
		t.Fatal("expected real content on the second request, session did not recover")
	}

	if closer, ok := clientSide.Writer.(io.Closer); ok {
		closer.Close()
	}
	select {
	case err := <-serveErr:
		if err != nil {
			t.Fatalf("Serve returned error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Serve did not return after client disconnect")
	}
}

// flakyInjector fails its first failCount calls (both KeyEvent and
// PointerEvent share one counter -- either message type is enough to prove
// the fix), then behaves like fakeInjector, recording every call that gets
// past the simulated failure.
type flakyInjector struct {
	fakeInjector
	failMu      sync.Mutex // guards failedSoFar -- deliberately distinct from fakeInjector's own embedded mu, which guards its recorded keys/pointers instead
	failCount   int
	failedSoFar int
}

func (f *flakyInjector) shouldFail() bool {
	f.failMu.Lock()
	defer f.failMu.Unlock()
	if f.failedSoFar < f.failCount {
		f.failedSoFar++
		return true
	}
	return false
}

func (f *flakyInjector) KeyEvent(down bool, keysym uint32) error {
	if f.shouldFail() {
		return errFakeInjectFailure
	}
	return f.fakeInjector.KeyEvent(down, keysym)
}

func (f *flakyInjector) PointerEvent(mask uint8, x, y uint16) error {
	if f.shouldFail() {
		return errFakeInjectFailure
	}
	return f.fakeInjector.PointerEvent(mask, x, y)
}

var errFakeInjectFailure = errors.New("fake SendInput failure (simulated UAC secure-desktop switch)")

// TestInjectorErrorDoesNotKillSession is the regression test for the
// real-hardware finding that a first version of the UAC-resilience fix was
// still incomplete: making Capture() errors non-fatal wasn't enough,
// because the read loop still treated any KeyEvent/PointerEvent injection
// error as fatal too. A UAC prompt's secure desktop is exactly the kind of
// condition that can make SendInput fail (this process's input is bound to
// winsta0\default, not the secure desktop) at the same time a technician,
// unaware anything changed, keeps clicking/typing -- so an injection
// failure needs the same "log it, keep going" treatment as a capture
// failure, not a torn-down connection. Confirms a failed KeyEvent/PointerEvent
// is dropped without ending the session, and a later successful one (the
// desktop having switched back) still gets through.
func TestInjectorErrorDoesNotKillSession(t *testing.T) {
	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()
	serverSide := pipeConn{Reader: c2sR, Writer: s2cW}
	clientSide := pipeConn{Reader: s2cR, Writer: c2sW}

	cap := &fakeCapturer{w: 4, h: 3}
	inj := &flakyInjector{failCount: 2} // fails the KeyEvent and PointerEvent below

	serveErr := make(chan error, 1)
	go func() { serveErr <- Serve(serverSide, cap, inj, nil) }()

	doClientHandshake(t, clientSide)

	// Both of these hit the simulated SendInput failure -- must not end
	// the session (proven below by the connection still being usable).
	sendKeyEvent(t, clientSide, true, 0xFF0D)
	sendPointerEvent(t, clientSide, 0x01, 100, 200)

	// The injection goroutine processes these independently of capture,
	// so a capture round trip no longer synchronizes with it -- wait for
	// both simulated failures to actually be consumed instead (see
	// waitFor's own doc comment).
	waitFor(t, 2*time.Second, func() bool {
		inj.failMu.Lock()
		defer inj.failMu.Unlock()
		return inj.failedSoFar >= 2
	}, "flaky injector did not see both simulated failures in time")

	if keys := inj.Keys(); len(keys) != 0 {
		t.Fatalf("expected the failed KeyEvent to be dropped, recorded %d", len(keys))
	}
	if pointers := inj.Pointers(); len(pointers) != 0 {
		t.Fatalf("expected the failed PointerEvent to be dropped, recorded %d", len(pointers))
	}

	// Session must still be alive: the simulated failure only affects the
	// first two calls, so this KeyEvent must get through and be recorded.
	sendKeyEvent(t, clientSide, false, 0xFF0D)
	waitFor(t, 2*time.Second, func() bool { return len(inj.Keys()) == 1 },
		"recovered KeyEvent was not recorded in time")

	keys := inj.Keys()
	if len(keys) != 1 || keys[0].down || keys[0].keysym != 0xFF0D {
		t.Fatalf("expected the recovered KeyEvent to be recorded, got %+v", keys)
	}

	// Also confirm the session as a whole (not just injection) survived --
	// a normal capture request should still work.
	sendFramebufferUpdateRequest(t, clientSide)
	readFramebufferUpdateFrom(t, clientSide)

	if closer, ok := clientSide.Writer.(io.Closer); ok {
		closer.Close()
	}
	select {
	case err := <-serveErr:
		if err != nil {
			t.Fatalf("Serve returned error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Serve did not return after client disconnect")
	}
}

// hangingCapturer's Capture never returns -- standing in for a GDI call
// that blocks outright (rather than cleanly erroring) when the active
// desktop switches away from the one beacon-screenshare.exe is bound to,
// e.g. a UAC prompt. A first version of the UAC-resilience fix only
// handled Capture() returning an error and real-hardware testing showed
// the session still died, consistent with a hang rather than a clean
// failure -- this is the regression test for that.
type hangingCapturer struct{ w, h uint16 }

func (h *hangingCapturer) Size() (uint16, uint16) { return h.w, h.h }
func (h *hangingCapturer) Capture(pf rfb.PixelFormat) (rfb.Rectangle, error) {
	select {} // blocks forever, deliberately
}

// desktopFollowingCapturer/desktopFollowingInjector additionally implement
// DesktopFollower, recording every FollowInputDesktop call -- confirms
// Serve's capture and injection goroutines actually invoke the optional
// interface when a Capturer/Injector implements it, independent of any
// real Windows desktop API (which this package's tests never touch).
type desktopFollowingCapturer struct {
	fakeCapturer
	mu      sync.Mutex
	follows int
}

func (d *desktopFollowingCapturer) FollowInputDesktop() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.follows++
	return nil
}

func (d *desktopFollowingCapturer) Follows() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.follows
}

type desktopFollowingInjector struct {
	fakeInjector
	mu      sync.Mutex
	follows int
}

func (d *desktopFollowingInjector) FollowInputDesktop() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.follows++
	return nil
}

func (d *desktopFollowingInjector) Follows() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.follows
}

func TestDesktopFollowerCalledBeforeCaptureAndInjection(t *testing.T) {
	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()
	serverSide := pipeConn{Reader: c2sR, Writer: s2cW}
	clientSide := pipeConn{Reader: s2cR, Writer: c2sW}

	cap := &desktopFollowingCapturer{fakeCapturer: fakeCapturer{w: 4, h: 3}}
	inj := &desktopFollowingInjector{}

	serveErr := make(chan error, 1)
	go func() { serveErr <- Serve(serverSide, cap, inj, nil) }()

	doClientHandshake(t, clientSide)

	sendFramebufferUpdateRequest(t, clientSide)
	readFramebufferUpdateFrom(t, clientSide)
	if cap.Follows() < 1 {
		t.Fatal("capture goroutine never called FollowInputDesktop")
	}

	sendKeyEvent(t, clientSide, true, 0xFF0D)
	waitFor(t, 2*time.Second, func() bool { return inj.Follows() >= 1 },
		"injection goroutine never called FollowInputDesktop")

	if closer, ok := clientSide.Writer.(io.Closer); ok {
		closer.Close()
	}
	select {
	case err := <-serveErr:
		if err != nil {
			t.Fatalf("Serve returned error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Serve did not return after client disconnect")
	}
}

func TestCaptureTimeoutDoesNotHangSession(t *testing.T) {
	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()
	serverSide := pipeConn{Reader: c2sR, Writer: s2cW}
	clientSide := pipeConn{Reader: s2cR, Writer: c2sW}

	cap := &hangingCapturer{w: 4, h: 3}
	inj := &fakeInjector{}

	serveErr := make(chan error, 1)
	go func() { serveErr <- Serve(serverSide, cap, inj, nil) }()

	doClientHandshake(t, clientSide)
	sendFramebufferUpdateRequest(t, clientSide)

	// A hung Capture() must still produce a bounded response (an empty
	// update) within roughly captureTimeout, not hang the test (or a real
	// session) forever.
	done := make(chan struct{})
	var rects []rfb.Rectangle
	go func() {
		rects = readFramebufferUpdateFrom(t, clientSide)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(captureTimeout + 2*time.Second):
		t.Fatal("session did not respond within captureTimeout + margin -- a hung Capture() is blocking the session again")
	}
	if len(rects) != 0 {
		t.Fatalf("expected an empty update after a capture timeout, got %d rectangles", len(rects))
	}

	if closer, ok := clientSide.Writer.(io.Closer); ok {
		closer.Close()
	}
	select {
	case err := <-serveErr:
		if err != nil {
			t.Fatalf("Serve returned error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Serve did not return after client disconnect")
	}
}

// sendSetEncodings sends a raw SetEncodings client message declaring
// support for the given pseudo-encodings -- no testHarness/free-function
// precedent existed for this before (no prior test exercised either
// pseudo-encoding's SetEncodings gating), so this builds the wire format
// directly from rfb.ReadClientMessage's own documented layout: type(1) +
// padding(1) + count(2, big-endian) + count*int32(big-endian).
func sendSetEncodings(t *testing.T, client io.Writer, encodings ...int32) {
	t.Helper()
	var buf bytes.Buffer
	buf.WriteByte(2) // SetEncodings message type
	buf.WriteByte(0) // padding
	var count [2]byte
	binary.BigEndian.PutUint16(count[:], uint16(len(encodings)))
	buf.Write(count[:])
	for _, enc := range encodings {
		var eb [4]byte
		binary.BigEndian.PutUint32(eb[:], uint32(enc))
		buf.Write(eb[:])
	}
	if _, err := client.Write(buf.Bytes()); err != nil {
		t.Fatalf("client: send SetEncodings: %v", err)
	}
}

// readFramebufferUpdateRects reads one FramebufferUpdate and returns each
// rectangle's header fields plus, for EncodingRaw only, its pixel bytes --
// unlike readFramebufferUpdateFrom (which assumes every rectangle is Raw,
// true for every test written before this one), this tolerates a mix of
// encodings in the same update, which a post-SwitchRequest update
// genuinely has (a DesktopSize pseudo-encoding rectangle, carrying zero
// pixel bytes per RFC 6143 §7.7.4, followed by ordinary Raw content).
func readFramebufferUpdateRects(t *testing.T, client io.Reader) []rfb.Rectangle {
	t.Helper()
	var hdr [4]byte
	if _, err := io.ReadFull(client, hdr[:]); err != nil {
		t.Fatalf("client: read FramebufferUpdate header: %v", err)
	}
	if hdr[0] != 0 {
		t.Fatalf("client: expected FramebufferUpdate (type 0), got %d", hdr[0])
	}
	n := binary.BigEndian.Uint16(hdr[2:4])
	rects := make([]rfb.Rectangle, n)
	for i := range rects {
		var rb [12]byte
		if _, err := io.ReadFull(client, rb[:]); err != nil {
			t.Fatalf("client: read rect header %d: %v", i, err)
		}
		x := binary.BigEndian.Uint16(rb[0:2])
		y := binary.BigEndian.Uint16(rb[2:4])
		w := binary.BigEndian.Uint16(rb[4:6])
		h := binary.BigEndian.Uint16(rb[6:8])
		enc := int32(binary.BigEndian.Uint32(rb[8:12]))
		rect := rfb.Rectangle{X: x, Y: y, W: w, H: h, Encoding: enc}
		switch enc {
		case rfb.EncodingRaw:
			pixels := make([]byte, int(w)*int(h)*4)
			if _, err := io.ReadFull(client, pixels); err != nil {
				t.Fatalf("client: read rect %d pixels: %v", i, err)
			}
			rect.Pixels = pixels
		case rfb.EncodingZRLE:
			// [4-byte big-endian length][that many compressed bytes] -- see
			// rfb.ZRLEEncoder.EncodeRect. Pixels holds the whole payload
			// (length prefix included) so a caller can hand it straight to
			// zrleStreamDecoder.decode.
			var lenBuf [4]byte
			if _, err := io.ReadFull(client, lenBuf[:]); err != nil {
				t.Fatalf("client: read rect %d ZRLE length: %v", i, err)
			}
			n := binary.BigEndian.Uint32(lenBuf[:])
			payload := make([]byte, 4+n)
			copy(payload[:4], lenBuf[:])
			if _, err := io.ReadFull(client, payload[4:]); err != nil {
				t.Fatalf("client: read rect %d ZRLE payload: %v", i, err)
			}
			rect.Pixels = payload
		}
		// EncodingDesktopSize (and any other pseudo-encoding this test
		// doesn't exercise) carries no pixel body to consume.
		rects[i] = rect
	}
	return rects
}

// zrleStreamDecoder incrementally decodes a sequence of ZRLE-encoded
// rectangle payloads read directly off the wire, maintaining one continuous
// zlib inflate stream across calls -- exactly what a real client does.
// Deliberately a hand-written reference independent of
// agent/internal/rfb's own tiling/CPIXEL logic (its helpers are unexported
// and in a different package anyway), the same "verify against an
// independent implementation, not the encoder's own code" approach that
// package's own zrle_test.go already uses.
type zrleStreamDecoder struct {
	t   *testing.T
	buf *bytes.Buffer
	zr  io.ReadCloser
}

func newZRLEStreamDecoder(t *testing.T) *zrleStreamDecoder {
	return &zrleStreamDecoder{t: t, buf: new(bytes.Buffer)}
}

// decode consumes one EncodeRect-shaped payload ([4-byte length][compressed
// bytes], as readFramebufferUpdateRects captures it for an EncodingZRLE
// rectangle) and returns the w*h*bytesPerPixel(pf) packed pixel bytes it
// decodes to.
func (d *zrleStreamDecoder) decode(payload []byte, w, h uint16, pf rfb.PixelFormat) []byte {
	d.t.Helper()
	if len(payload) < 4 {
		d.t.Fatalf("ZRLE payload too short: %d bytes", len(payload))
	}
	n := binary.BigEndian.Uint32(payload[0:4])
	if uint32(len(payload)-4) != n {
		d.t.Fatalf("ZRLE payload length field = %d, actual compressed bytes = %d", n, len(payload)-4)
	}
	d.buf.Write(payload[4:])
	if d.zr == nil {
		zr, err := zlib.NewReader(d.buf)
		if err != nil {
			d.t.Fatalf("zlib.NewReader: %v", err)
		}
		d.zr = zr
	}

	bytesPerPixel := int(pf.BitsPerPixel) / 8
	cpw := bytesPerPixel
	if pf.BitsPerPixel == 32 && pf.Depth <= 24 {
		cpw = 3
	}
	rowBytes := int(w) * bytesPerPixel
	packed := make([]byte, rowBytes*int(h))

	const tileSize = 64
	for ty := 0; ty < int(h); ty += tileSize {
		th := tileSize
		if remaining := int(h) - ty; th > remaining {
			th = remaining
		}
		for tx := 0; tx < int(w); tx += tileSize {
			tw := tileSize
			if remaining := int(w) - tx; tw > remaining {
				tw = remaining
			}

			var sub [1]byte
			if _, err := io.ReadFull(d.zr, sub[:]); err != nil {
				d.t.Fatalf("ZRLE: read subencoding: %v", err)
			}
			if sub[0] != 0 {
				d.t.Fatalf("ZRLE: subencoding = %d, want Raw (0)", sub[0])
			}

			tilePixels := make([]byte, tw*th*cpw)
			if _, err := io.ReadFull(d.zr, tilePixels); err != nil {
				d.t.Fatalf("ZRLE: read tile pixels: %v", err)
			}

			for ry := 0; ry < th; ry++ {
				rowStart := (ty+ry)*rowBytes + tx*bytesPerPixel
				for rx := 0; rx < tw; rx++ {
					src := tilePixels[(ry*tw+rx)*cpw : (ry*tw+rx+1)*cpw]
					dst := packed[rowStart+rx*bytesPerPixel : rowStart+rx*bytesPerPixel+bytesPerPixel]
					if cpw == bytesPerPixel {
						copy(dst, src)
						continue
					}
					if pf.BigEndian {
						dst[0] = 0
						copy(dst[1:], src)
					} else {
						copy(dst[:3], src)
						dst[3] = 0
					}
				}
			}
		}
	}
	return packed
}

// packedTestFrame builds a w x h buffer already packed to pf via
// rfb.PackRow, the same way agent/internal/screencapture's real
// GDICapturer.Capture produces its output -- a deterministic per-pixel
// pattern (distinct per row/column) so a decode bug that mixes up
// coordinates doesn't hide behind a uniform color.
func packedTestFrame(w, h uint16, pf rfb.PixelFormat) []byte {
	bytesPerPixel := int(pf.BitsPerPixel) / 8
	rowBytes := int(w) * bytesPerPixel
	packed := make([]byte, rowBytes*int(h))
	srcRow := make([]byte, int(w)*4)
	for y := 0; y < int(h); y++ {
		for x := 0; x < int(w); x++ {
			srcRow[x*4+0] = byte(x*7 + y) // B
			srcRow[x*4+1] = byte(x + y*3) // G
			srcRow[x*4+2] = byte(x ^ y)   // R
			srcRow[x*4+3] = 0xFF          // A, ignored by PackRow
		}
		rfb.PackRow(packed[y*rowBytes:(y+1)*rowBytes], pf, srcRow)
	}
	return packed
}

// zrleFakeCapturer behaves like fakeCapturer but actually packs its
// synthetic pixel data via rfb.PackRow (see packedTestFrame) instead of
// fakeCapturer's simpler byte(i%256) fill. That simpler pattern is fine
// everywhere else in this file -- Raw encoding is a verbatim passthrough of
// whatever Capture returns -- but ZRLE's CPIXEL truncation relies on a real
// invariant only PackRow actually guarantees (the always-zero padding byte
// for a 32bpp/depth<=24 pixel format); an arbitrary byte pattern doesn't
// honor that, and truncating it would genuinely lose real (if synthetic)
// data, not just look like a bug.
type zrleFakeCapturer struct {
	w, h uint16
}

func (z *zrleFakeCapturer) Size() (uint16, uint16) { return z.w, z.h }

func (z *zrleFakeCapturer) Capture(pf rfb.PixelFormat) (rfb.Rectangle, error) {
	return rfb.Rectangle{X: 0, Y: 0, W: z.w, H: z.h, Pixels: packedTestFrame(z.w, z.h, pf)}, nil
}

// TestZRLEUsedWhenClientDeclaresSupport confirms Serve actually switches
// ordinary content rectangles to EncodingZRLE once a client declares
// support via SetEncodings, and that the compressed bytes really do decode
// back to fakeCapturer's known pattern -- not just that the Encoding field
// changed. 100x70 is deliberately not a multiple of ZRLE's 64x64 tile size,
// exercising real edge-tile clipping over the wire, not just in
// agent/internal/rfb's own unit tests.
func TestZRLEUsedWhenClientDeclaresSupport(t *testing.T) {
	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()
	serverSide := pipeConn{Reader: c2sR, Writer: s2cW}
	clientSide := pipeConn{Reader: s2cR, Writer: c2sW}

	cap := &zrleFakeCapturer{w: 100, h: 70} // not a multiple of ZRLE's 64x64 tile size
	inj := &fakeInjector{}

	serveErr := make(chan error, 1)
	go func() { serveErr <- Serve(serverSide, cap, inj, nil) }()

	doClientHandshake(t, clientSide)
	sendSetEncodings(t, clientSide, rfb.EncodingZRLE)

	sendFramebufferUpdateRequest(t, clientSide)
	rects := readFramebufferUpdateRects(t, clientSide)
	if len(rects) == 0 {
		t.Fatal("expected at least one rectangle")
	}

	dec := newZRLEStreamDecoder(t)
	var reassembled []byte
	for _, r := range rects {
		if r.Encoding != rfb.EncodingZRLE {
			t.Fatalf("rect encoding = %d, want EncodingZRLE (16) once the client declares support", r.Encoding)
		}
		reassembled = append(reassembled, dec.decode(r.Pixels, r.W, r.H, defaultPixelFormat())...)
	}
	want := packedTestFrame(100, 70, defaultPixelFormat())
	if !bytes.Equal(reassembled, want) {
		t.Fatal("decoded ZRLE pixel data does not match the capturer's known pattern")
	}

	if closer, ok := clientSide.Writer.(io.Closer); ok {
		closer.Close()
	}
	select {
	case err := <-serveErr:
		if err != nil {
			t.Fatalf("Serve returned error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Serve did not return after client disconnect")
	}
}

// TestZRLENotUsedWithoutDeclaredSupport is the fallback-path regression
// test: a client that declares support for other encodings but never
// EncodingZRLE must keep getting plain Raw content, exactly as before this
// feature existed -- most of the pre-existing tests in this file already
// prove this implicitly (they never send SetEncodings at all), but this
// makes the "ZRLE is opt-in per client" contract explicit and readable on
// its own.
func TestZRLENotUsedWithoutDeclaredSupport(t *testing.T) {
	h := newTestHarness(t, 4, 3)
	sendSetEncodings(t, h.client, rfb.EncodingCursorPseudo, rfb.EncodingDesktopSize)

	// requestUpdate() already asserts every rectangle is EncodingRaw --
	// see readFramebufferUpdate's own t.Fatalf on any other encoding.
	rects := h.requestUpdate()
	if len(rects) != 1 {
		t.Fatalf("rect count = %d, want 1", len(rects))
	}

	h.closeAndWaitClean()
}

// TestZRLEStreamContinuesAcrossSwitchRequest is the regression test for the
// deliberate design choice in Serve's capture goroutine: the ZRLEEncoder is
// created once for the whole connection and never touched by the
// SwitchRequest case, because its zlib stream belongs to the RFB
// connection, not to whichever Capturer happens to be active. One
// zrleStreamDecoder spans both the pre- and post-switch updates below --
// if the server ever started resetting the encoder on a switch (a fresh
// zlib.Writer emits a new stream header mid-stream), this decoder would
// either hard-fail with an inflate error or, worse, silently decode
// garbage that the final byte-equality check below would still catch.
func TestZRLEStreamContinuesAcrossSwitchRequest(t *testing.T) {
	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()
	serverSide := pipeConn{Reader: c2sR, Writer: s2cW}
	clientSide := pipeConn{Reader: s2cR, Writer: c2sW}

	cap1 := &zrleFakeCapturer{w: 100, h: 70}
	inj1 := &fakeInjector{}
	switchRequests := make(chan SwitchRequest, 1)

	serveErr := make(chan error, 1)
	go func() { serveErr <- Serve(serverSide, cap1, inj1, switchRequests) }()

	doClientHandshake(t, clientSide)
	sendSetEncodings(t, clientSide, rfb.EncodingZRLE, rfb.EncodingDesktopSize)

	dec := newZRLEStreamDecoder(t)

	sendFramebufferUpdateRequest(t, clientSide)
	before := readFramebufferUpdateRects(t, clientSide)
	var beforePixels []byte
	for _, r := range before {
		if r.Encoding != rfb.EncodingZRLE {
			t.Fatalf("pre-switch rect encoding = %d, want EncodingZRLE", r.Encoding)
		}
		beforePixels = append(beforePixels, dec.decode(r.Pixels, r.W, r.H, defaultPixelFormat())...)
	}
	wantBefore := packedTestFrame(100, 70, defaultPixelFormat())
	if !bytes.Equal(beforePixels, wantBefore) {
		t.Fatal("pre-switch decoded pixels do not match the capturer's known pattern")
	}

	cap2 := &zrleFakeCapturer{w: 90, h: 50}
	inj2 := &fakeInjector{}
	switchRequests <- SwitchRequest{Capturer: cap2, Injector: inj2}

	after := readFramebufferUpdateRects(t, clientSide)
	var afterPixels []byte
	sawZRLEContent := false
	for _, r := range after {
		if r.Encoding == rfb.EncodingDesktopSize {
			continue
		}
		if r.Encoding != rfb.EncodingZRLE {
			t.Fatalf("post-switch content rect encoding = %d, want EncodingZRLE", r.Encoding)
		}
		sawZRLEContent = true
		afterPixels = append(afterPixels, dec.decode(r.Pixels, r.W, r.H, defaultPixelFormat())...)
	}
	if !sawZRLEContent {
		t.Fatal("post-switch update had no ZRLE content rectangle")
	}
	wantAfter := packedTestFrame(90, 50, defaultPixelFormat())
	if !bytes.Equal(afterPixels, wantAfter) {
		t.Fatal("post-switch decoded pixels do not match the new capturer's known pattern -- ZRLE stream may have been reset across the switch")
	}

	if closer, ok := clientSide.Writer.(io.Closer); ok {
		closer.Close()
	}
	select {
	case err := <-serveErr:
		if err != nil {
			t.Fatalf("Serve returned error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Serve did not return after client disconnect")
	}
}

// TestSwitchRequestResizesInPlace proves the actual property Web Remote's
// Displays switcher depends on: sending a SwitchRequest swaps the live
// Capturer/Injector without tearing down the connection, and the client
// learns about the new dimensions via an EncodingDesktopSize rectangle on
// the very next update -- with no new FramebufferUpdateRequest from the
// client needed in between, confirming the self-nudge described in
// Serve's own doc comment actually fires rather than waiting on the
// client's own next request.
func TestSwitchRequestResizesInPlace(t *testing.T) {
	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()
	serverSide := pipeConn{Reader: c2sR, Writer: s2cW}
	clientSide := pipeConn{Reader: s2cR, Writer: c2sW}

	cap1 := &fakeCapturer{w: 4, h: 3}
	inj1 := &fakeInjector{}
	switchRequests := make(chan SwitchRequest, 1)

	serveErr := make(chan error, 1)
	go func() { serveErr <- Serve(serverSide, cap1, inj1, switchRequests) }()

	doClientHandshake(t, clientSide)
	sendSetEncodings(t, clientSide, rfb.EncodingDesktopSize)

	// Baseline: an ordinary request against the original 4x3 capturer.
	sendFramebufferUpdateRequest(t, clientSide)
	baseline := readFramebufferUpdateRects(t, clientSide)
	if len(baseline) != 1 || baseline[0].Encoding != rfb.EncodingRaw || baseline[0].W != 4 || baseline[0].H != 3 {
		t.Fatalf("baseline update: got %+v, want one 4x3 Raw rect", baseline)
	}

	cap2 := &fakeCapturer{w: 8, h: 6}
	inj2 := &fakeInjector{}
	switchRequests <- SwitchRequest{Capturer: cap2, Injector: inj2}

	// Deliberately no sendFramebufferUpdateRequest here -- the switch
	// itself must produce an update on its own.
	rects := readFramebufferUpdateRects(t, clientSide)

	var sawDesktopSize, sawNewContent bool
	for _, r := range rects {
		if r.Encoding == rfb.EncodingDesktopSize {
			sawDesktopSize = true
			if r.W != 8 || r.H != 6 {
				t.Fatalf("DesktopSize rect: got %dx%d, want 8x6", r.W, r.H)
			}
		}
		if r.Encoding == rfb.EncodingRaw && r.W == 8 && r.H == 6 {
			sawNewContent = true
		}
	}
	if !sawDesktopSize {
		t.Fatalf("post-switch update had no EncodingDesktopSize rectangle: %+v", rects)
	}
	if !sawNewContent {
		t.Fatalf("post-switch update had no Raw content from the new 8x6 capturer: %+v", rects)
	}
	if cap1.captures == 0 {
		t.Fatal("expected at least one capture from the original capturer before the switch")
	}
	if cap2.captures == 0 {
		t.Fatal("expected at least one capture from the new capturer after the switch")
	}

	// Input must now reach the new injector, not the old one.
	sendKeyEvent(t, clientSide, true, 0x61)
	waitFor(t, time.Second, func() bool { return len(inj2.Keys()) == 1 }, "new injector never received the post-switch KeyEvent")
	if len(inj1.Keys()) != 0 {
		t.Fatalf("old injector received a KeyEvent after the switch: %+v", inj1.Keys())
	}

	if closer, ok := clientSide.Writer.(io.Closer); ok {
		closer.Close()
	}
	select {
	case err := <-serveErr:
		if err != nil {
			t.Fatalf("Serve returned error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Serve did not return after client disconnect")
	}
}

// readUpdateStatusNames reads one FramebufferUpdate and returns the names of
// any DesktopName (-307) rectangles in it. Raw rectangles are consumed by size.
func readUpdateStatusNames(t *testing.T, client io.Reader) []string {
	t.Helper()
	var hdr [4]byte
	if _, err := io.ReadFull(client, hdr[:]); err != nil {
		t.Fatalf("client: read FramebufferUpdate header: %v", err)
	}
	if hdr[0] != 0 {
		t.Fatalf("client: expected FramebufferUpdate (type 0), got %d", hdr[0])
	}
	var names []string
	for i := 0; i < int(binary.BigEndian.Uint16(hdr[2:4])); i++ {
		var rb [12]byte
		if _, err := io.ReadFull(client, rb[:]); err != nil {
			t.Fatalf("client: read rect header: %v", err)
		}
		w, h := binary.BigEndian.Uint16(rb[4:6]), binary.BigEndian.Uint16(rb[6:8])
		switch enc := int32(binary.BigEndian.Uint32(rb[8:12])); enc {
		case rfb.EncodingDesktopName:
			var lb [4]byte
			if _, err := io.ReadFull(client, lb[:]); err != nil {
				t.Fatalf("client: read name length: %v", err)
			}
			name := make([]byte, binary.BigEndian.Uint32(lb[:]))
			if _, err := io.ReadFull(client, name); err != nil {
				t.Fatalf("client: read name: %v", err)
			}
			names = append(names, string(name))
		case rfb.EncodingRaw:
			if _, err := io.ReadFull(client, make([]byte, int(w)*int(h)*4)); err != nil {
				t.Fatalf("client: read raw rect: %v", err)
			}
		default:
			t.Fatalf("client: unexpected encoding %d in this test", enc)
		}
	}
	return names
}

// alwaysFailingCapturer fails every Capture until recover is closed.
type alwaysFailingCapturer struct {
	w, h    uint16
	recover chan struct{}
}

func (f *alwaysFailingCapturer) Size() (uint16, uint16) { return f.w, f.h }
func (f *alwaysFailingCapturer) Capture(pf rfb.PixelFormat) (rfb.Rectangle, error) {
	select {
	case <-f.recover:
		return rfb.Rectangle{W: f.w, H: f.h, Pixels: make([]byte, int(f.w)*int(f.h)*4)}, nil
	default:
		return rfb.Rectangle{}, errFakeCaptureFailure
	}
}

// TestNoDisplayNoticeSentAfterSustainedCaptureFailure: capture failing
// continuously (a minimized or disconnected RDP session) must tell a client
// that declared DesktopName support, once, and clear the notice when capture
// recovers. A client that never declared it must get nothing.
func TestNoDisplayNoticeSentAfterSustainedCaptureFailure(t *testing.T) {
	old := noDisplayAfter
	noDisplayAfter = 100 * time.Millisecond
	defer func() { noDisplayAfter = old }()

	run := func(declare bool) (during, after []string) {
		c2sR, c2sW := io.Pipe()
		s2cR, s2cW := io.Pipe()
		serverSide := pipeConn{Reader: c2sR, Writer: s2cW}
		clientSide := pipeConn{Reader: s2cR, Writer: c2sW}
		cap := &alwaysFailingCapturer{w: 4, h: 3, recover: make(chan struct{})}
		go Serve(serverSide, cap, &fakeInjector{}, nil)
		doClientHandshake(t, clientSide)
		if declare {
			sendSetEncodings(t, clientSide, rfb.EncodingDesktopName)
		}

		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			sendFramebufferUpdateRequest(t, clientSide)
			if n := readUpdateStatusNames(t, clientSide); len(n) > 0 {
				during = append(during, n...)
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		// Once sent, it must not repeat on later failed updates.
		for i := 0; i < 3; i++ {
			sendFramebufferUpdateRequest(t, clientSide)
			during = append(during, readUpdateStatusNames(t, clientSide)...)
		}
		close(cap.recover)
		sendFramebufferUpdateRequest(t, clientSide)
		after = readUpdateStatusNames(t, clientSide)
		clientSide.Writer.(io.Closer).Close()
		return
	}

	during, after := run(true)
	if len(during) != 1 || during[0] != StatusNoDisplay {
		t.Fatalf("while failing: got %v, want exactly one %q", during, StatusNoDisplay)
	}
	if len(after) != 1 || after[0] != StatusDisplayOK {
		t.Fatalf("after recovery: got %v, want exactly one %q", after, StatusDisplayOK)
	}

	during, after = run(false)
	if len(during) != 0 || len(after) != 0 {
		t.Fatalf("client without DesktopName support must get no notice, got %v / %v", during, after)
	}
}

// staticCapturer reports "nothing changed" (a zero-height rectangle) until
// change is called, then one real frame.
type staticCapturer struct {
	w, h    uint16
	mu      sync.Mutex
	changed bool
	calls   int
}

func (s *staticCapturer) Size() (uint16, uint16) { return s.w, s.h }

func (s *staticCapturer) change() {
	s.mu.Lock()
	s.changed = true
	s.mu.Unlock()
}

func (s *staticCapturer) Capture(pf rfb.PixelFormat) (rfb.Rectangle, error) {
	time.Sleep(5 * time.Millisecond) // stand in for the real capturer's pacing
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if !s.changed {
		return rfb.Rectangle{}, nil
	}
	s.changed = false
	return rfb.Rectangle{W: s.w, H: s.h, Pixels: make([]byte, int(s.w)*int(s.h)*4)}, nil
}

// An unchanged screen must not be answered with an empty update: the request
// is held and answered as soon as something changes, and answered anyway
// after idleKeepalive so a silent connection still shows signs of life.
func TestUnchangedRequestHeldUntilChange(t *testing.T) {
	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()
	server := pipeConn{Reader: c2sR, Writer: s2cW}
	client := pipeConn{Reader: s2cR, Writer: c2sW}
	cap := &staticCapturer{w: 8, h: 8}
	done := make(chan error, 1)
	go func() { done <- Serve(server, cap, &fakeInjector{}, nil) }()
	doClientHandshake(t, client)

	got := make(chan []rfb.Rectangle, 1)
	sendFramebufferUpdateRequest(t, client)
	go func() { got <- readFramebufferUpdateFrom(t, client) }()

	select {
	case <-got:
		t.Fatal("got an update for an unchanged screen")
	case <-time.After(300 * time.Millisecond):
	}

	cap.change()
	select {
	case rects := <-got:
		if len(rects) == 0 {
			t.Fatal("expected the changed frame, got an empty update")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("changed frame was not pushed to the pending request")
	}

	old := idleKeepalive
	idleKeepalive = 100 * time.Millisecond
	defer func() { idleKeepalive = old }()
	sendFramebufferUpdateRequest(t, client)
	go func() { got <- readFramebufferUpdateFrom(t, client) }()
	select {
	case rects := <-got:
		if len(rects) != 0 {
			t.Fatalf("keepalive should be empty, got %d rects", len(rects))
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no keepalive update")
	}

	client.Writer.(io.Closer).Close()
	<-done
}
