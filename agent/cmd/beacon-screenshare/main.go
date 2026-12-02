//go:build windows

// beacon-screenshare is a standalone, Windows-only helper launched into a
// logged-in user's own desktop session by the SYSTEM-context agent service
// (via agent/internal/usersession.RunAsActiveUser/RunAsSession/
// RunAsSessionAsSystem -- see agent/internal/session/screenshare.go), one
// process per Web Remote session. It dials the relay WebSocket directly
// (never the main agent process) and runs a minimal RFB server against the
// real GDI screen capture and SendInput injection backends, so the whole
// capture+injection loop happens natively inside the target session with no
// window-station tricks needed.
//
// Usage: beacon-screenshare.exe --session-id=<id> --ws-url=<wss://...> [--report-token=<token>] [--monitor=<device-name>] [--require-consent]
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime/debug"
	"time"

	"github.com/gorilla/websocket"
	"golang.org/x/sys/windows"

	"github.com/synertek-cloud-services/beacon/agent/internal/credential"
	"github.com/synertek-cloud-services/beacon/agent/internal/rfbserver"
	"github.com/synertek-cloud-services/beacon/agent/internal/screencapture"
	"github.com/synertek-cloud-services/beacon/agent/internal/screeninject"
	"github.com/synertek-cloud-services/beacon/agent/internal/usersession"
	"github.com/synertek-cloud-services/beacon/agent/internal/win32"
)

func main() {
	// This is a -H=windowsgui binary with no console -- without redirecting
	// output somewhere durable, a crash, a failed dial, or a failed
	// capturer init is completely invisible: log.Fatal's default os.Stderr
	// write goes nowhere anyone can ever see, and the browser side just
	// times out after 70s with zero diagnostic trail anywhere. Found live:
	// a real "Web Remote doesn't connect" report had nothing in the main
	// agent's own agent.log either, since that's a different process and
	// this one was never wired to log anywhere at all.
	//
	// Writes to its own beacon-screenshare.log, not agent.log, deliberately
	// -- that same live report also turned up agent.log itself sitting
	// completely silent on the affected device (a still-unexplained
	// recurrence of the exact lost-startup-race class setupLogging exists
	// to fix), so sharing that path risks this logging losing the same
	// race for the same reason, for a second time, on the same box. A
	// fresh, differently-named file gets its own independent shot at
	// opening cleanly regardless of whatever's going on with agent.log.
	// Same retry-forever-on-a-lost-startup-race pattern either way,
	// proven in agent/cmd/agent/main.go's setupLogging.
	setupLogging(credential.Dir())

	sessionID := flag.String("session-id", "", "Beacon session ID")
	wsURL := flag.String("ws-url", "", "relay WebSocket URL")
	reportToken := flag.String("report-token", "", "per-session token authenticating the displays report (optional)")
	monitorFlag := flag.String("monitor", "", "target monitor's real GDI device name, e.g. \\\\.\\DISPLAY2 (optional, defaults to the primary monitor)")
	requireConsent := flag.Bool("require-consent", false, "show an Accept/Decline prompt and wait for a response before connecting (issue #86)")
	flag.Parse()

	log.Printf("beacon-screenshare: session %s: starting", *sessionID)

	// A panic here would otherwise be entirely silent for the same reason
	// log.Fatal's default output was -- no console, nothing else redirects
	// panic output anywhere durable. Recovering and logging it (then still
	// exiting non-zero) turns a completely invisible crash into at least
	// one diagnosable line.
	defer func() {
		if r := recover(); r != nil {
			log.Printf("beacon-screenshare: session %s: PANIC: %v\n%s", *sessionID, r, debug.Stack())
			os.Exit(1)
		}
	}()

	if *wsURL == "" {
		log.Fatal("beacon-screenshare: --ws-url is required")
	}

	// Issue #86: gate the relay dial on an on-screen Accept/Decline prompt
	// when the worker determined this session needs end-user consent
	// (company/device policy, resolved in POST /v1/sessions -- see
	// runScreenShare's own doc comment). Safe to run before the dial: the
	// consent report is a plain HTTP POST independent of the relay
	// WebSocket, and the browser side already connects to the relay
	// immediately regardless of when the agent side dials, so delaying
	// this dial doesn't violate the documented "client connects before the
	// agent" ordering requirement.
	if *requireConsent {
		if !promptConsent(*sessionID, *wsURL, *reportToken) {
			log.Printf("beacon-screenshare: session %s: consent not granted, not connecting", *sessionID)
			return
		}
	}

	conn, _, err := websocket.DefaultDialer.Dial(*wsURL, nil)
	if err != nil {
		log.Fatalf("beacon-screenshare: session %s: dial: %v", *sessionID, err)
	}
	defer conn.Close()
	log.Printf("beacon-screenshare: session %s: connected to relay", *sessionID)

	// DPI awareness must be on before the very first screen-dimension call.
	// Until it is, Windows reports virtualized sizes on a scaled display (a
	// 1920x1080 screen at 150% reads as 1280x720), the monitor rect below then
	// covers only the top-left of the real screen, and the viewer shows a
	// zoomed, cropped desktop with clicks landing in the wrong place. An RDP
	// session inherits the connecting machine's scaling, so this shows up
	// whenever the technician-side or RDP-client display is scaled.
	if err := win32.EnableDPIAwareness(); err != nil {
		log.Printf("beacon-screenshare: session %s: enable DPI awareness: %v (continuing)", *sessionID, err)
	}

	monitors, err := win32.EnumMonitors()
	if err != nil {
		log.Fatalf("beacon-screenshare: session %s: enumerate monitors: %v", *sessionID, err)
	}
	log.Printf("beacon-screenshare: session %s: %d monitor(s) enumerated", *sessionID, len(monitors))

	// Best-effort, fire-and-forget -- a technician who never sees a
	// monitor list just gets no Displays switcher, not a broken session.
	// The RFB connection below doesn't depend on this succeeding at all.
	if *reportToken != "" {
		go reportDisplays(*sessionID, *wsURL, *reportToken, monitors)
	}

	targetRect := primaryMonitorRect(monitors)
	if *monitorFlag != "" {
		found := false
		for _, m := range monitors {
			if m.DeviceName == *monitorFlag {
				targetRect = m.Rect
				found = true
				break
			}
		}
		if !found {
			// A stale selection (e.g. the requested monitor was
			// disconnected since the technician picked it) falls back to
			// the primary rather than failing the session outright --
			// still capturing something beats refusing to connect.
			log.Printf("beacon-screenshare: session %s: requested monitor %q not found, falling back to primary", *sessionID, *monitorFlag)
		}
	}

	cap, err := screencapture.NewCapturerForMonitor(targetRect)
	if err != nil {
		log.Fatalf("beacon-screenshare: session %s: capturer: %v", *sessionID, err)
	}
	width, height := cap.Size()
	log.Printf("beacon-screenshare: session %s: capturer ready (%dx%d)", *sessionID, width, height)
	inj := screeninject.NewForMonitor(targetRect)

	// switchRequests feeds rfbserver.Serve's in-place monitor-switch
	// mechanism (see agent/internal/rfbserver's SwitchRequest) -- this
	// replaced Web Remote's original monitor-switch design (opening a
	// whole new session per switch) once real-hardware testing found that
	// took 10+ seconds. Only wired up when a report token is present:
	// without one, this process has no way to authenticate a poll against
	// the worker anyway (see reportDisplays' own reasoning), and a nil
	// channel is exactly what Serve expects from a caller that never
	// switches.
	var switchRequests chan rfbserver.SwitchRequest
	if *reportToken != "" {
		switchRequests = make(chan rfbserver.SwitchRequest, 1)
		go pollSwitchMonitor(*sessionID, *wsURL, *reportToken, monitors, *monitorFlag, switchRequests)
		go pollFileRequests(*sessionID, *wsURL, *reportToken)
	}

	if err := rfbserver.Serve(newWSByteStream(conn), cap, inj, switchRequests); err != nil {
		log.Printf("beacon-screenshare: session %s: Serve: %v", *sessionID, err)
	}
	log.Printf("beacon-screenshare: session %s: closed", *sessionID)
}

// switchPollInterval is deliberately much shorter than a check-in cycle --
// there's no cold-device-polling-cost concern here the way Fast Poll has
// to worry about for the main agent (see worker/src/lib/fastPoll.ts's own
// doc comment): this poll only exists while one specific Web Remote
// session is already open, against the one worker this device is already
// talking to, not a whole fleet.
const switchPollInterval = 1 * time.Second

// pollSwitchMonitor polls GET .../switch-monitor and, on a change from
// whatever monitor is currently active, builds a fresh Capturer/Injector
// for the newly-requested monitor and hands it to Serve via
// switchRequests -- Serve does the actual in-place swap and pushes the RFB
// DesktopSize update; this function only ever decides *when* a switch is
// needed and *what* to switch to.
func pollSwitchMonitor(sessionID, wsURLStr, reportToken string, monitors []win32.MonitorInfo, initialMonitor string, switchRequests chan<- rfbserver.SwitchRequest) {
	pollURL, err := deriveSessionURL(wsURLStr, sessionID, "switch-monitor")
	if err != nil {
		log.Printf("beacon-screenshare: session %s: poll switch-monitor: bad ws-url: %v", sessionID, err)
		return
	}

	current := initialMonitor // "" means the primary monitor, matching --monitor's own default
	for {
		time.Sleep(switchPollInterval)

		req, err := http.NewRequest(http.MethodGet, pollURL, nil)
		if err != nil {
			continue
		}
		req.Header.Set("Authorization", "Bearer "+reportToken)
		resp, err := reportClient.Do(req)
		if err != nil {
			continue // transient network blip -- try again next tick
		}
		var body struct {
			Monitor string `json:"monitor"`
		}
		decodeErr := json.NewDecoder(resp.Body).Decode(&body)
		resp.Body.Close()
		if decodeErr != nil || resp.StatusCode != http.StatusOK {
			continue
		}

		if body.Monitor == "" || body.Monitor == current {
			continue // nothing new requested, or already applied
		}

		rect, found := monitorRectByName(monitors, body.Monitor)
		if !found {
			// Same "still capturing something beats refusing" reasoning as
			// the startup --monitor fallback above -- a stale request
			// (e.g. the technician's client sent an old device name from
			// before a topology change) shouldn't be a hard failure.
			log.Printf("beacon-screenshare: session %s: switch requested to unknown monitor %q, ignoring", sessionID, body.Monitor)
			current = body.Monitor // don't keep retrying the same bad request every tick
			continue
		}

		newCap, err := screencapture.NewCapturerForMonitor(rect)
		if err != nil {
			log.Printf("beacon-screenshare: session %s: switch to %q: new capturer: %v", sessionID, body.Monitor, err)
			continue
		}
		newInj := screeninject.NewForMonitor(rect)
		current = body.Monitor
		log.Printf("beacon-screenshare: session %s: switching to monitor %q", sessionID, body.Monitor)
		switchRequests <- rfbserver.SwitchRequest{Capturer: newCap, Injector: newInj}
	}
}

// monitorRectByName looks up a monitor's rect by its real GDI device name
// out of an already-enumerated list -- shared by both the startup
// --monitor flag handling and pollSwitchMonitor, though kept inline at
// startup (a one-time lookup with different fallback logging) rather than
// routed through this helper there, to avoid disturbing that
// already-working, already-logged code path for this change.
func monitorRectByName(monitors []win32.MonitorInfo, deviceName string) (win32.RECT, bool) {
	for _, m := range monitors {
		if m.DeviceName == deviceName {
			return m.Rect, true
		}
	}
	return win32.RECT{}, false
}

// ── Web Remote file transfer ────────────────────────────────────────────
// Toolbar icon -> Upload/Download -> a file picker, same shape described
// directly from real Datto RMM usage. Same poll-for-work shape as
// pollSwitchMonitor above, against worker/src/routes/sessions.ts's
// .../file-requests routes -- see that file's own doc comment for the
// full request/result shapes this mirrors.

const fileRequestPollInterval = 1 * time.Second

type fileRequestEntry struct {
	Name       string `json:"name"`
	IsDir      bool   `json:"is_dir"`
	SizeBytes  int64  `json:"size_bytes"`
	ModifiedAt int64  `json:"modified_at"`
	// Label, when set, is a friendly name for Name (a full path), used for
	// the quick-access shortcuts listed above the drives.
	Label string `json:"label,omitempty"`
}

// pollFileRequests polls GET .../file-requests/next for a browse/download/
// upload request and services it -- runs for the life of the process,
// same as pollSwitchMonitor.
func pollFileRequests(sessionID, wsURLStr, reportToken string) {
	nextURL, err := deriveSessionURL(wsURLStr, sessionID, "file-requests/next")
	if err != nil {
		log.Printf("beacon-screenshare: session %s: poll file-requests: bad ws-url: %v", sessionID, err)
		return
	}

	for {
		time.Sleep(fileRequestPollInterval)

		req, err := http.NewRequest(http.MethodGet, nextURL, nil)
		if err != nil {
			continue
		}
		req.Header.Set("Authorization", "Bearer "+reportToken)
		resp, err := reportClient.Do(req)
		if err != nil {
			continue
		}
		var next struct {
			ID      string          `json:"id"`
			Type    string          `json:"type"`
			Request json.RawMessage `json:"request"`
		}
		decodeErr := json.NewDecoder(resp.Body).Decode(&next)
		resp.Body.Close()
		if decodeErr != nil || resp.StatusCode != http.StatusOK || next.ID == "" {
			continue // nothing pending, or a transient error -- try again next tick
		}

		// Dispatched on its own goroutine, not called inline -- the worker
		// now atomically claims a request before handing it out (see its
		// own doc comment on GET .../file-requests/next), so it's safe for
		// this loop to move straight on to the next poll tick without
		// waiting for this one to finish. Without this, a single slow or
		// stuck request (a large directory scan, a flaky blob GET/result
		// POST) blocked every later, unrelated request behind it for as
		// long as it took to resolve -- found live: a brand-new, tiny
		// upload timed out completely because an earlier request in the
		// same session hadn't resolved yet.
		go dispatchFileRequest(sessionID, wsURLStr, reportToken, next.ID, next.Type, next.Request)
	}
}

// dispatchFileRequest runs one file-request handler on its own goroutine,
// recovering from a panic the same way main() does for the top-level
// goroutine -- this process has no console (-H=windowsgui), so an
// unrecovered panic on a goroutine main()'s own defer/recover doesn't cover
// would silently take down the whole beacon-screenshare.exe process (and
// the live RFB session with it) with zero diagnostic trail, exactly the
// failure mode main()'s own recover() exists to guard against.
func dispatchFileRequest(sessionID, wsURLStr, reportToken, reqID, reqType string, rawRequest json.RawMessage) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("beacon-screenshare: session %s: file-request %s: PANIC: %v\n%s", sessionID, reqID, r, debug.Stack())
			postFileRequestResult(sessionID, wsURLStr, reportToken, reqID, nil, fmt.Sprintf("internal error: %v", r))
		}
	}()
	switch reqType {
	case "browse":
		handleBrowseRequest(sessionID, wsURLStr, reportToken, reqID, rawRequest)
	case "upload":
		handleUploadRequest(sessionID, wsURLStr, reportToken, reqID, rawRequest)
	case "download":
		handleDownloadRequest(sessionID, wsURLStr, reportToken, reqID, rawRequest)
	default:
		// Previously just logged with nothing reported back -- left the
		// request permanently 'pending' (now 'claimed') with no way for
		// the technician to ever find out. Report it as a clean failure
		// instead.
		log.Printf("beacon-screenshare: session %s: file-request %s: unknown type %q", sessionID, reqID, reqType)
		postFileRequestResult(sessionID, wsURLStr, reportToken, reqID, nil, fmt.Sprintf("unknown request type %q", reqType))
	}
}

// postFileRequestResult reports a 'browse' listing or an 'upload' outcome
// back to the worker. A non-empty errMsg marks the request failed; result
// is only meaningful otherwise.
func postFileRequestResult(sessionID, wsURLStr, reportToken, reqID string, result any, errMsg string) {
	resultURL, err := deriveSessionURL(wsURLStr, sessionID, fmt.Sprintf("file-requests/%s/result", reqID))
	if err != nil {
		log.Printf("beacon-screenshare: session %s: file-request %s: bad ws-url: %v", sessionID, reqID, err)
		return
	}
	body, err := json.Marshal(struct {
		Result any    `json:"result,omitempty"`
		Error  string `json:"error,omitempty"`
	}{Result: result, Error: errMsg})
	if err != nil {
		log.Printf("beacon-screenshare: session %s: file-request %s: marshal result: %v", sessionID, reqID, err)
		return
	}
	req, err := http.NewRequest(http.MethodPost, resultURL, bytes.NewReader(body))
	if err != nil {
		return
	}
	req.Header.Set("Authorization", "Bearer "+reportToken)
	req.Header.Set("Content-Type", "application/json")
	resp, err := reportClient.Do(req)
	if err != nil {
		log.Printf("beacon-screenshare: session %s: file-request %s: report result: %v", sessionID, reqID, err)
		return
	}
	resp.Body.Close()
}

// handleBrowseRequest lists a directory (or, for an empty path, the
// available drive roots -- the same starting point a normal Windows file
// browser shows) and reports the listing back.
func handleBrowseRequest(sessionID, wsURLStr, reportToken, reqID string, rawRequest json.RawMessage) {
	var req struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal(rawRequest, &req); err != nil {
		postFileRequestResult(sessionID, wsURLStr, reportToken, reqID, nil, "malformed request")
		return
	}

	var entries []fileRequestEntry
	if req.Path == "" {
		entries = append(listShortcuts(), listDriveRoots()...)
	} else {
		dirEntries, err := os.ReadDir(req.Path)
		if err != nil {
			postFileRequestResult(sessionID, wsURLStr, reportToken, reqID, nil, err.Error())
			return
		}
		for _, de := range dirEntries {
			info, err := de.Info()
			if err != nil {
				continue // a file that vanished/errored between ReadDir and Info -- skip, not fatal
			}
			entries = append(entries, fileRequestEntry{
				Name:       de.Name(),
				IsDir:      de.IsDir(),
				SizeBytes:  info.Size(),
				ModifiedAt: info.ModTime().Unix(),
			})
		}
	}
	postFileRequestResult(sessionID, wsURLStr, reportToken, reqID, struct {
		Entries []fileRequestEntry `json:"entries"`
	}{Entries: entries}, "")
}

// listShortcuts returns the signed-in user's Desktop, Documents and
// Downloads folders (plus OneDrive-redirected copies when they exist) so a
// technician doesn't have to walk down from C:\ to find them. Each is
// reported as a full-path Name with a friendly Label, so the browser can
// open it with no extra logic. Missing folders are skipped, and any failure
// to resolve the user just means no shortcuts, never a failed listing.
func listShortcuts() []fileRequestEntry {
	sessionID, err := usersession.CurrentSessionID()
	if err != nil {
		return nil
	}
	username, err := usersession.UsernameForSession(sessionID)
	if err != nil || username == "" {
		return nil
	}
	home := filepath.Join(`C:\Users`, username)
	candidates := []struct{ label, path string }{
		{"Desktop", filepath.Join(home, "Desktop")},
		{"Documents", filepath.Join(home, "Documents")},
		{"Downloads", filepath.Join(home, "Downloads")},
		{"Desktop (OneDrive)", filepath.Join(home, "OneDrive", "Desktop")},
		{"Documents (OneDrive)", filepath.Join(home, "OneDrive", "Documents")},
	}
	var entries []fileRequestEntry
	for _, c := range candidates {
		if info, err := os.Stat(c.path); err == nil && info.IsDir() {
			entries = append(entries, fileRequestEntry{Name: c.path, IsDir: true, Label: c.label})
		}
	}
	return entries
}

// listDriveRoots enumerates existing drive letters C: through Z: (A/B
// skipped -- legacy floppy-drive letters, never real on a modern machine)
// by simply stat-ing each one, the same "known, simple default, not a
// WMI/WNetEnumResource enumeration" scoping-down convention this codebase
// applies elsewhere rather than a more thorough but heavier volume
// enumeration API.
func listDriveRoots() []fileRequestEntry {
	var entries []fileRequestEntry
	for letter := 'C'; letter <= 'Z'; letter++ {
		root := fmt.Sprintf("%c:\\", letter)
		if info, err := os.Stat(root); err == nil && info.IsDir() {
			entries = append(entries, fileRequestEntry{Name: root, IsDir: true})
		}
	}
	return entries
}

// handleUploadRequest fetches the file bytes the technician already
// uploaded to the worker and writes them to the target session's real
// logged-on user's Desktop -- resolved via this process's own WTS session
// ID (see usersession.CurrentSessionID's doc comment for why that's
// always correct here regardless of whether this helper is running under
// the user's own token or a relocated SYSTEM one).
func handleUploadRequest(sessionID, wsURLStr, reportToken, reqID string, rawRequest json.RawMessage) {
	var req struct {
		Filename  string `json:"filename"`
		SizeBytes int64  `json:"size_bytes"`
	}
	if err := json.Unmarshal(rawRequest, &req); err != nil || req.Filename == "" {
		postFileRequestResult(sessionID, wsURLStr, reportToken, reqID, nil, "malformed request")
		return
	}

	destDir, err := resolveDesktopPath()
	if err != nil {
		postFileRequestResult(sessionID, wsURLStr, reportToken, reqID, nil, fmt.Sprintf("resolve desktop path: %v", err))
		return
	}
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		postFileRequestResult(sessionID, wsURLStr, reportToken, reqID, nil, fmt.Sprintf("create desktop path: %v", err))
		return
	}

	blobURL, err := deriveSessionURL(wsURLStr, sessionID, fmt.Sprintf("files/%s/blob", reqID))
	if err != nil {
		postFileRequestResult(sessionID, wsURLStr, reportToken, reqID, nil, "bad ws-url")
		return
	}
	getReq, err := http.NewRequest(http.MethodGet, blobURL, nil)
	if err != nil {
		postFileRequestResult(sessionID, wsURLStr, reportToken, reqID, nil, err.Error())
		return
	}
	getReq.Header.Set("Authorization", "Bearer "+reportToken)
	resp, err := reportClient.Do(getReq)
	if err != nil {
		postFileRequestResult(sessionID, wsURLStr, reportToken, reqID, nil, err.Error())
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		postFileRequestResult(sessionID, wsURLStr, reportToken, reqID, nil, fmt.Sprintf("worker returned %d", resp.StatusCode))
		return
	}

	destPath := filepath.Join(destDir, filepath.Base(req.Filename))
	f, err := os.Create(destPath)
	if err != nil {
		postFileRequestResult(sessionID, wsURLStr, reportToken, reqID, nil, err.Error())
		return
	}
	_, copyErr := io.Copy(f, resp.Body)
	closeErr := f.Close()
	if copyErr != nil {
		postFileRequestResult(sessionID, wsURLStr, reportToken, reqID, nil, copyErr.Error())
		return
	}
	if closeErr != nil {
		postFileRequestResult(sessionID, wsURLStr, reportToken, reqID, nil, closeErr.Error())
		return
	}
	log.Printf("beacon-screenshare: session %s: file-request %s: wrote %s", sessionID, reqID, destPath)
	postFileRequestResult(sessionID, wsURLStr, reportToken, reqID, struct{}{}, "")
}

// resolveDesktopPath resolves the real logged-on user's Desktop folder for
// this process's own session -- C:\Users\<username>\Desktop, the standard
// non-redirected-profile path. Known, accepted limitation, stated
// directly rather than silently assumed: a domain environment with
// folder redirection (Desktop pointed at a network share via Group
// Policy) resolves to the wrong, nonexistent local path -- real per-user
// profile-folder resolution needs SHGetKnownFolderPath against that
// user's own profile, a heavier mechanism not built here, matching this
// codebase's existing "known default path, not the fully general case"
// convention (e.g. the reboot marker's fixed path, the elevated menu
// script's fixed temp path).
func resolveDesktopPath() (string, error) {
	sessionID, err := usersession.CurrentSessionID()
	if err != nil {
		return "", err
	}
	username, err := usersession.UsernameForSession(sessionID)
	if err != nil || username == "" {
		return "", fmt.Errorf("resolve username for session %d: %w", sessionID, err)
	}
	return filepath.Join(`C:\Users`, username, "Desktop"), nil
}

// handleDownloadRequest reads the requested remote file and streams it to
// the worker's .../upload-result endpoint (raw bytes, not a JSON result --
// this is the one file-request type that carries real file content
// through the worker), which stores it in R2 for the technician's browser
// to then download.
func handleDownloadRequest(sessionID, wsURLStr, reportToken, reqID string, rawRequest json.RawMessage) {
	var req struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal(rawRequest, &req); err != nil || req.Path == "" {
		postFileRequestResult(sessionID, wsURLStr, reportToken, reqID, nil, "malformed request")
		return
	}

	info, err := os.Stat(req.Path)
	if err != nil {
		postFileRequestResult(sessionID, wsURLStr, reportToken, reqID, nil, err.Error())
		return
	}
	if info.IsDir() {
		postFileRequestResult(sessionID, wsURLStr, reportToken, reqID, nil, "path is a directory, not a file")
		return
	}
	f, err := os.Open(req.Path)
	if err != nil {
		postFileRequestResult(sessionID, wsURLStr, reportToken, reqID, nil, err.Error())
		return
	}
	defer f.Close()

	resultURL, err := deriveSessionURL(wsURLStr, sessionID, fmt.Sprintf("file-requests/%s/upload-result", reqID))
	if err != nil {
		postFileRequestResult(sessionID, wsURLStr, reportToken, reqID, nil, "bad ws-url")
		return
	}
	putReq, err := http.NewRequest(http.MethodPost, resultURL, f)
	if err != nil {
		postFileRequestResult(sessionID, wsURLStr, reportToken, reqID, nil, err.Error())
		return
	}
	putReq.Header.Set("Authorization", "Bearer "+reportToken)
	putReq.Header.Set("X-File-Name", url.QueryEscape(filepath.Base(req.Path)))
	putReq.Header.Set("X-File-Size", fmt.Sprintf("%d", info.Size()))
	putReq.Header.Set("Content-Type", "application/octet-stream")
	putReq.ContentLength = info.Size()

	// A dedicated, longer-timeout client -- reportClient's 10s budget
	// (fine for the small JSON/metadata calls it otherwise handles) isn't
	// enough for a real file transfer, which can legitimately take longer
	// than that up to the 100 MiB cap the worker enforces.
	uploadClient := &http.Client{Timeout: 2 * time.Minute}
	resp, err := uploadClient.Do(putReq)
	if err != nil {
		postFileRequestResult(sessionID, wsURLStr, reportToken, reqID, nil, err.Error())
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		postFileRequestResult(sessionID, wsURLStr, reportToken, reqID, nil, fmt.Sprintf("worker returned %d: %s", resp.StatusCode, body))
		return
	}
	log.Printf("beacon-screenshare: session %s: file-request %s: uploaded %s (%d bytes)", sessionID, reqID, req.Path, info.Size())
	// The worker's own upload-result handler already marks the request
	// completed on a 200 -- no separate .../result call needed here,
	// unlike browse/upload above (which have no bytes of their own to
	// send, so .../result is their only report-back mechanism).
}

// primaryMonitorRect picks the primary monitor's rect out of an
// EnumMonitors result, falling back to the first entry if (contrary to
// how every real system is configured) none is flagged primary -- still
// capturing something beats refusing to start.
func primaryMonitorRect(monitors []win32.MonitorInfo) win32.RECT {
	for _, m := range monitors {
		if m.Primary {
			return m.Rect
		}
	}
	if len(monitors) > 0 {
		return monitors[0].Rect
	}
	return win32.RECT{}
}

// displayInfo is one entry in the JSON array POSTed to
// worker/src/routes/sessions.ts's POST .../displays -- field names and
// shape must match what that route (and, downstream, WebRemotePage.vue's
// Displays switcher) expects.
type displayInfo struct {
	DeviceName string `json:"device_name"`
	Index      int    `json:"index"`
	Primary    bool   `json:"primary"`
	Width      int32  `json:"width"`
	Height     int32  `json:"height"`
	X          int32  `json:"x"`
	Y          int32  `json:"y"`
}

// reportClient is a dedicated, short-timeout HTTP client for
// reportDisplays below -- mirrors agent/internal/updater's own dedicated-
// timeout-client convention, so a hung request here can never block the
// RFB session itself, which doesn't depend on this call at all.
var reportClient = &http.Client{Timeout: 10 * time.Second}

// reportDisplays POSTs the enumerated monitor list back to the worker,
// authenticated by the per-session report-token -- never the device's own
// long-lived credential, deliberately: this process runs inside the
// less-trusted interactive user's own session, not the SYSTEM-context
// agent, so only a narrowly-scoped, session-specific token is ever handed
// to it.
func reportDisplays(sessionID, wsURLStr, reportToken string, monitors []win32.MonitorInfo) {
	reportURL, err := deriveSessionURL(wsURLStr, sessionID, "displays")
	if err != nil {
		log.Printf("beacon-screenshare: session %s: report displays: bad ws-url: %v", sessionID, err)
		return
	}

	displays := make([]displayInfo, len(monitors))
	for i, m := range monitors {
		displays[i] = displayInfo{
			DeviceName: m.DeviceName,
			Index:      i,
			Primary:    m.Primary,
			Width:      m.Rect.Right - m.Rect.Left,
			Height:     m.Rect.Bottom - m.Rect.Top,
			X:          m.Rect.Left,
			Y:          m.Rect.Top,
		}
	}
	body, err := json.Marshal(struct {
		Displays []displayInfo `json:"displays"`
	}{Displays: displays})
	if err != nil {
		log.Printf("beacon-screenshare: session %s: report displays: marshal: %v", sessionID, err)
		return
	}

	req, err := http.NewRequest(http.MethodPost, reportURL, bytes.NewReader(body))
	if err != nil {
		log.Printf("beacon-screenshare: session %s: report displays: build request: %v", sessionID, err)
		return
	}
	req.Header.Set("Authorization", "Bearer "+reportToken)
	req.Header.Set("Content-Type", "application/json")

	resp, err := reportClient.Do(req)
	if err != nil {
		log.Printf("beacon-screenshare: session %s: report displays: %v", sessionID, err)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		log.Printf("beacon-screenshare: session %s: report displays: worker returned %d", sessionID, resp.StatusCode)
	}
}

// consentTimeout bounds how long promptConsent waits for a response before
// treating it as declined-by-timeout. Same goroutine+select+timer shape
// already proven in agent/internal/rfbserver's captureWithTimeout for a
// Win32 call with no native cancellation (MessageBox blocks its calling
// goroutine indefinitely otherwise). A timeout leaves that goroutine
// permanently blocked on the still-open dialog -- harmless, since main()
// returns right after (see its own call site), and Windows destroys every
// window owned by a terminated process, so there's no orphaned-dialog risk.
const consentTimeout = 30 * time.Second

const (
	consentIDYes = 6 // well-known, stable Win32 MessageBox return value -- matches beacon-tray's own promptReboot
)

// promptConsent shows a blocking Accept/Decline MessageBox (issue #86) and
// reports the outcome to the worker via POST .../consent -- same
// report-token auth as reportDisplays -- before the caller ever dials the
// relay. Returns true only on an explicit Yes within consentTimeout.
// Deliberately generic wording: no plumbing exists to carry the requesting
// technician's identity down through the open_session command payload.
func promptConsent(sessionID, wsURLStr, reportToken string) bool {
	result := make(chan bool, 1)
	go func() {
		title, _ := windows.UTF16PtrFromString("Beacon Remote Support")
		text, _ := windows.UTF16PtrFromString(
			"A support technician is requesting remote access to this computer.\n\nAllow access?")
		ret, err := windows.MessageBox(0, text, title, windows.MB_YESNO|windows.MB_ICONQUESTION|windows.MB_TOPMOST)
		if err != nil {
			log.Printf("beacon-screenshare: session %s: consent prompt: %v", sessionID, err)
			result <- false
			return
		}
		result <- ret == consentIDYes
	}()

	accepted := false
	status := "declined"
	select {
	case accepted = <-result:
		if accepted {
			status = "accepted"
		}
	case <-time.After(consentTimeout):
		status = "timed_out"
	}

	reportConsent(sessionID, wsURLStr, reportToken, status)
	return accepted
}

// reportConsent POSTs the Accept/Decline/timeout outcome back to the
// worker, same request shape as reportDisplays (report-token auth, best-
// effort -- a failed report doesn't change what this process already
// decided to do next).
func reportConsent(sessionID, wsURLStr, reportToken, status string) {
	reportURL, err := deriveSessionURL(wsURLStr, sessionID, "consent")
	if err != nil {
		log.Printf("beacon-screenshare: session %s: report consent: bad ws-url: %v", sessionID, err)
		return
	}
	body, err := json.Marshal(struct {
		Status string `json:"status"`
	}{Status: status})
	if err != nil {
		log.Printf("beacon-screenshare: session %s: report consent: marshal: %v", sessionID, err)
		return
	}

	req, err := http.NewRequest(http.MethodPost, reportURL, bytes.NewReader(body))
	if err != nil {
		log.Printf("beacon-screenshare: session %s: report consent: build request: %v", sessionID, err)
		return
	}
	req.Header.Set("Authorization", "Bearer "+reportToken)
	req.Header.Set("Content-Type", "application/json")

	resp, err := reportClient.Do(req)
	if err != nil {
		log.Printf("beacon-screenshare: session %s: report consent: %v", sessionID, err)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		log.Printf("beacon-screenshare: session %s: report consent: worker returned %d", sessionID, resp.StatusCode)
	}
}

// deriveSessionURL builds a same-session HTTP API endpoint from the same
// relay WebSocket URL this process was already given (--ws-url), rather
// than needing a separate worker-URL flag -- wss://host/v1/sessions/<id>/ws
// becomes https://host/v1/sessions/<id>/<endpoint> (ws/wss -> http/https,
// same host, sessionID already known independently). Shared by
// reportDisplays ("displays") and pollSwitchMonitor ("switch-monitor").
func deriveSessionURL(wsURLStr, sessionID, endpoint string) (string, error) {
	u, err := url.Parse(wsURLStr)
	if err != nil {
		return "", err
	}
	scheme := "https"
	if u.Scheme == "ws" {
		scheme = "http"
	}
	return fmt.Sprintf("%s://%s/v1/sessions/%s/%s", scheme, u.Host, sessionID, endpoint), nil
}

// setupLogging mirrors agent/cmd/agent/main.go's function of the same name
// almost verbatim -- same lost-startup-race root cause, same fix (try
// once synchronously, then retry every 5s indefinitely in the background
// until it succeeds), a different target file (see main's own comment on
// why: independent from agent.log on purpose). Not extracted into a shared
// package: it's ~15 lines, and both call sites already independently
// import unrelated things (this one has no existing dependency on
// anything setupLogging would need to be factored alongside).
//
// f is listed first in both MultiWriter calls below, not os.Stderr --
// see agent/cmd/agent/main.go's own setupLogging doc comment for the
// real, live-root-caused reason: io.MultiWriter stops at the first
// writer that errors, and os.Stderr commonly has an invalid handle for
// a process with no console (true for this helper too, launched with no
// console of its own into the target session), which would otherwise
// silently block the file -- the one sink that actually matters here --
// from ever receiving a single byte.
func setupLogging(credDir string) {
	if err := os.MkdirAll(credDir, 0o755); err != nil {
		return
	}
	logPath := filepath.Join(credDir, "beacon-screenshare.log")
	if f, err := os.OpenFile(logPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
		log.SetOutput(io.MultiWriter(f, os.Stderr))
		return
	}
	go func() {
		for {
			time.Sleep(5 * time.Second)
			f, err := os.OpenFile(logPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
			if err != nil {
				continue
			}
			log.SetOutput(io.MultiWriter(f, os.Stderr))
			log.Printf("beacon-screenshare: beacon-screenshare.log opened (delayed -- initial attempt lost a startup sharing-mode race)")
			return
		}
	}()
}

// idleReadTimeout bounds how long this process waits for a client message
// before treating the session as dead -- found live as the root cause of a
// real production D1-quota incident: an abandoned Web Remote session (e.g.
// the browser tab closed or the network dropped without a clean WebSocket
// close reaching this process) left ReadMessage blocked forever with
// nothing to unblock it, so Serve never returned and this process, along
// with its two 1-second poll loops (pollSwitchMonitor, pollFileRequests),
// kept running -- and kept hitting the worker -- indefinitely. Safe to set
// this fairly low: real noVNC always re-requests a FramebufferUpdate
// immediately after receiving one (see rfbserver.Serve's own doc comment),
// so a genuinely-connected session -- even one showing a perfectly static,
// idle desktop -- produces a new client message well under a second apart.
// Only a session with no client on the other end at all goes this long
// without one.
const idleReadTimeout = 90 * time.Second

// wsByteStream adapts a *websocket.Conn into an io.ReadWriter, buffering
// leftover bytes between ReadMessage calls -- unlike shell.go's unbounded
// PTY byte stream, noVNC can and does batch multiple RFB client messages
// into one outgoing WebSocket frame (e.g. SetPixelFormat+SetEncodings+the
// first FramebufferUpdateRequest arrive together right after ServerInit).
// A naive one-ReadMessage-per-Read adapter would silently drop everything
// in a batched frame after the first message.
type wsByteStream struct {
	conn *websocket.Conn
	buf  []byte
}

func newWSByteStream(conn *websocket.Conn) *wsByteStream {
	// Armed here, before the first read, rather than left unset until the
	// first successful message -- a session that never receives a single
	// client message (a relay/dial problem, not just an abandoned one)
	// must still be bounded, not block forever waiting for a first read
	// that resets a deadline that was never set.
	conn.SetReadDeadline(time.Now().Add(idleReadTimeout))
	return &wsByteStream{conn: conn}
}

func (s *wsByteStream) Read(p []byte) (int, error) {
	for len(s.buf) == 0 {
		mt, data, err := s.conn.ReadMessage()
		if err != nil {
			return 0, err
		}
		// A real message arrived -- the client is still genuinely there.
		// Push the idle deadline back out rather than only setting it once
		// at connect time.
		s.conn.SetReadDeadline(time.Now().Add(idleReadTimeout))
		if mt == websocket.BinaryMessage {
			s.buf = data
		}
		// Non-binary frames (e.g. a stray text/control frame) are
		// silently skipped -- RFB has no legitimate use for one here.
	}
	n := copy(p, s.buf)
	s.buf = s.buf[n:]
	return n, nil
}

func (s *wsByteStream) Write(p []byte) (int, error) {
	if err := s.conn.WriteMessage(websocket.BinaryMessage, p); err != nil {
		return 0, err
	}
	return len(p), nil
}
