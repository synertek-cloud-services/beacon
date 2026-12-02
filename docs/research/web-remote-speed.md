# Making Web Remote faster

Status: **step 1 partly done** (2026-12-02): idle chatter fixed in #276, see
"Results so far". The rest is not started. Written so work can resume in a new
session; the "Where the time goes today" section describes `main` at `523fa14`,
before #276, and may age. Background and measurements are in [voxl-evaluation.md](voxl-evaluation.md)
(sections 2, 6 and 8), which this note summarises and orders.

## Where the time goes today

Web Remote is noVNC 1.7.0 in the browser, the `SessionRelay` Durable Object in
the middle, and a Go RFB server in `beacon-screenshare.exe` on the device.

- **Frame rate is tied to round-trip time.** The server sends one update per
  client request. `ContinuousUpdates` and `Fence` are not implemented, although
  noVNC offers both. At 80 ms RTT that caps the frame rate near 12 per second
  however fast the device is.
- **Idle chatter.** A static screen still exchanges a request and an empty
  update, up to about 30 messages per second each way. That is load and cost
  (Durable Object requests, shared Worker budget), not pixels.
- **Row-range diffing.** The capturer sends one changed band, from the first to
  the last changed row. Two small changes at the top and bottom resend almost
  the whole screen.
- **Raw-only ZRLE tiles.** Tiles are zlib-compressed but only as Raw ZRLE; no
  palette or run-length tiles.
- **1 s polls** run during a session: monitor switching and
  `file-requests/next`.

## Results so far (2026-12-02)

Measured on a Vultr Windows Server 2022 VM (LAX) through the sandbox relay. A
Go RFB client connected as the viewer, sent a key press to a small window that
flips black/white on any key (instant repaint, no app draw time; it needs
keyboard focus), and timed the first non-empty update. n=30 to 40 per run. The
Start menu is a bad stimulus (it takes hundreds of ms to draw) and cursor moves
produce no frame at all (DXGI treats cursor-only changes as "no change").

| Build | Idle updates/s | Key to pixels p50 | p90 |
|---|---|---|---|
| Before (answer an unchanged screen with an empty update) | 6.3 | 241 ms | 341 ms |
| #276: hold the request until the screen changes (same wifi) | 0 | 209 ms | 232 ms |
| #276 on a better link | 0 | 175 to 191 ms | 200 to 278 ms |

- About 70 ms of the ~190 ms is on the device (input injection, repaint,
  capture). The rest is network and relay; viewer, relay and VM were in one
  region, so relay placement is not the problem. The probe machine's own wifi
  was a large part of it.
- Pacing DXGI capture from the last produced frame instead of the last call
  (to skip the 33 ms sleep while idle) made no measurable difference
  (p50 179/177 ms vs 175/191). Not shipped.
- Click-to-result latency is now close to the network floor. The remaining
  options only matter if frame rate or bandwidth is the complaint.

## Options, in the order to try them

1. **Idle chatter and polling** (est. 2 to 4 days). **Idle chatter done in #276**; the 1 s polls (monitor switch, `file-requests/next`) remain. Wait for DXGI dirty frames
   instead of answering empty updates; replace the 1 s polls with a push over the
   session or longer intervals. Cuts relay load and cost, and is a prerequisite
   for measuring anything else cleanly.
2. **`ContinuousUpdates` + `Fence`** with a bounded in-flight window. Removes
   the round-trip cap on frame rate; helps most on slow or distant links. Voxl's
   `hub.rs` is a reference for the flow-control idea.
3. **Rectangle-level diffing** in `agent/internal/screencapture` (replace the
   single row range with changed rectangles or tiles).
4. **Better tile encodings** (palette/RLE ZRLE tiles) if bandwidth, not latency,
   is the complaint after 1 to 3.
5. **H.264** (est. 2 to 4 weeks plus an agent release). noVNC 1.7.0 already
   decodes RFB encoding 50 (H.264); the agent has no encoder. Windows Media
   Foundation is the candidate. The biggest bandwidth cut and the biggest job.
   **H.265 is not an option**: noVNC has no H.265 decoder.

## Proof of concept for H.264 (1 week, before committing to it)

Add `ContinuousUpdates` only as far as needed to measure frame rate with real
latency, encode with Media Foundation, and compare against today's ZRLE on the
same scripts: typing, scrolling a web page, dragging a window, idle. Measure
bytes sent, FPS at 5 ms and 80 ms RTT, input-to-display latency, helper CPU and
memory, and relay message count. Proposed bar: at least 3x less bandwidth on
motion, 20 FPS or better at 80 ms RTT, under about one core at 1080p on a 4
vCPU client, and the encoder works or falls back cleanly on every test machine.
These thresholds are proposals.

## Questions to ask first

Which part feels slow: a laggy mouse and typing (input latency, options 1 to 2),
a low frame rate (options 2 to 3), or a slow first connection (the agent picks up
a session on its next check-in; the wake socket already shortens this)? That
decides where to start. It was asked on 2026-12-02 and not yet answered.

## Where the code is

| Piece | Path |
|---|---|
| RFB server loop, update requests, DesktopName notice | `agent/internal/rfbserver` |
| Wire encoding, ZRLE | `agent/internal/rfb` |
| GDI/DXGI capture, diffing | `agent/internal/screencapture` |
| Helper, polls (monitor switch, file requests) | `agent/cmd/beacon-screenshare/main.go` |
| Relay | `worker/src/durable-objects/session-relay.ts` |
| Viewer | `dashboard/src/pages/WebRemotePage.vue` |

## Test setup that worked

The persistent sandbox plus a throwaway Vultr Windows Server 2022 VM
(`docs/SANDBOX.md`): deploy the Worker and upload the built agent to the sandbox,
RDP in, run the install command. Delete the VM afterwards.
