# Voxl evaluation for Beacon remote desktop

Status: **decided 2026-12-02: do not adopt Voxl.** Kept as a record of the evaluation and of the H.264 idea, which is shelved, not scheduled. Nothing in this document was implemented.
Reviewed 2026-11-29: Voxl `4f307cb` (v0.4.0 plus one fix) and Beacon `9a262e3`. Statements about Beacon describe that commit; the relay credential changes in #265 are noted where they differ.

Evidence labels used below:

- **Code**: read in the source at the commits above.
- **Upstream claim**: stated by the project, not reproduced here.
- **External**: web source, mostly secondary. Re-check before relying on it.
- **Inference / estimate**: my judgement.

Nothing was run, so no performance or behaviour claim here is measured.

## 1. Executive summary

**Recommendation: do not adopt Voxl as Beacon's remote desktop engine. Improve the engine Beacon has, starting with H.264.**

- Voxl's one large advantage is its video pipeline: H.264, damage-driven encoding and ack-based rate control. That is a real gap in Beacon.
- The dashboard side of that gap is already closed. Beacon ships noVNC 1.7.0, which decodes H.264 (RFB encoding 50) with WebCodecs and advertises it automatically (code: `core/decoders/h264.js`, `core/rfb.js`). Beacon's agent needs an encoder, not a new stack.
- Voxl is a listening HTTP server for headless VMs and sandboxes. It has no dial-out mode, no per-user auth, no consent, no Ctrl+Alt+Del, and no Windows monitor switching. Beacon already has all of these.
- A Voxl binary links x264 and is therefore distributed under the GPL (upstream claim, README; consistent with x264's license).
- The project is about seven weeks old.
- Borrow ideas from it instead: flow control, keyboard layout handling, two-way clipboard, idle behaviour.

Voxl would become interesting if Linux or macOS desktop remote control becomes a requirement, and only after it matures.

## 2. Beacon's current remote access

### Web Remote

```
Browser (noVNC) --WSS--> Worker --> SessionRelay DO <--WSS-- beacon-screenshare.exe (in the user's session)
                                                              ^ launched by the SYSTEM agent service
```

| Layer | Where | Reusable with any engine |
|---|---|---|
| Session creation, RBAC, consent policy, activity log | `worker/src/routes/sessions.ts` | Yes |
| Byte-agnostic relay | `worker/src/durable-objects/session-relay.ts` | Yes |
| Command delivery and wake | `commands` table, `DeviceHub` | Yes |
| Session targeting, SYSTEM relocation, Elevate | `agent/internal/usersession`, `agent/internal/session/screenshare.go` | Yes |
| Ctrl+Alt+Del | `agent/internal/sas` | Yes (service side) |
| Consent prompt, file transfer, monitor switch | `agent/cmd/beacon-screenshare` | Consent yes (before engine start); others are tied to the helper |
| RFB server, ZRLE, GDI/DXGI capture, injection | `agent/internal/{rfb,rfbserver,screencapture,screeninject}` | RFB only |
| Viewer | `dashboard/src/pages/WebRemotePage.vue` | Toolbar yes; protocol is RFB |

Strengths: MSP behaviours (UAC secure desktop, logon screen, RDS session picker, consent, SAS, "screen isn't available" notice, GDI to DXGI fallback) built from real-hardware failures; pure Go with `CGO_ENABLED=0` cross-builds; no inbound ports.

Weaknesses (code):

1. **Compression.** ZRLE uses only Raw tiles inside zlib (`rfb/zrle.go`). Change detection is a row range, not a rectangle (`screencapture/diff.go`), so two small changes at the top and bottom resend nearly the whole screen.
2. **Frame rate is bound to round-trip time.** One update per client request; `ContinuousUpdates` and `Fence` are not implemented, although noVNC offers both.
3. **Chatty when idle.** A static desktop still exchanges a request and an empty update, up to about 30 times a second each way.
4. **Polling.** The helper polls `switch-monitor` and `file-requests/next` every second for the life of the session (about 2 Worker requests per second, each reading D1).
5. **Input.** US-layout keysym table; no dead keys or non-US punctuation (`x11keysym/keysym.go`).
6. **Clipboard** is local to remote only (typed as keystrokes).
7. Windows only.

Items 1 to 5 can be fixed without changing the architecture.

### Remote Shell

Independent of this decision. Voxl has no equivalent.

### RustDesk

Partly built: settings, per-company enable, on-demand install, unattended password handling and ID capture (`agent/internal/executor/install_rustdesk_windows.go`). Phase 2b (consent parity, self-hosted server import, tray hiding) is not built, and the install command has not been run end to end on a real device. It is a native-client handoff: the technician installs RustDesk, and sessions bypass Beacon's relay, RBAC at connect time and session audit. The self-hosted web client is a paid Server Pro feature (external: [RustDesk pricing](https://rustdesk.com/pricing.html)).

## 3. Voxl: what the source shows

### Maturity

| | |
|---|---|
| First commit | 2026-10-12 |
| Commits | 107; 88 by one author |
| Releases | v0.1.0 to v0.4.0 in about five weeks; crate only, **no prebuilt binaries** |
| GitHub | about 2,070 stars, 113 forks, 34 open issues and PRs |
| Stated purpose | Headless VMs and sandboxes for CI and computer-use agents (README FAQ) |
| Dependency alerts | [PR #81](https://github.com/tembo/voxl/pull/81), which reports CVEs in `zip`, is still open; `Cargo.lock` still pins `zip` 7.3.0. Not independently assessed. |

### Capabilities

| Claim | Finding (code) |
|---|---|
| H.264 over WebSocket, WebCodecs | Real. x264 `zerolatency`, CRF with VBV, per-macroblock change hints, delay-based rate control (`video.rs`, `encoder.rs`, `hub.rs`). |
| Keyboard and mouse | Real and better than Beacon's on layouts: `VkKeyScanExW`, Unicode fallback, high-resolution scroll, touch. AltGr issue open for Windows viewer to macOS host ([#119](https://github.com/tembo/voxl/issues/119)). |
| Clipboard both ways | Real, text and images (`win/desktop.rs`). |
| File and folder transfer | Real, over separate HTTP routes, **confined to one root folder** (`files.rs`). |
| Audio and microphone | Real. Windows microphone needs a third-party virtual cable. |
| Dynamic resolution | Real, off by default. On Windows it **changes the physical display mode** to the nearest available one (`win/screen.rs`). |
| Screenshot and recording | `/screenshot` and `/record` (MP4 of the stream, no cursor, 300 s default cap). Not a session-audit recording system. |
| Windows | DXGI Desktop Duplication only, no GDI fallback (`win/capture.rs`). CI runs a Notepad smoke test on a runner desktop. |
| Linux | X11 only. Wayland is an open, experimental, view-only PR ([#78](https://github.com/tembo/voxl/pull/78)). |
| macOS | ScreenCaptureKit. Open reliability items: [#97](https://github.com/tembo/voxl/issues/97), [#98](https://github.com/tembo/voxl/pull/98). Exits when the display sleeps. |
| Hardware encoding | None. macOS VideoToolbox is an open PR ([#114](https://github.com/tembo/voxl/pull/114)); NVENC is an idea ([#80](https://github.com/tembo/voxl/issues/80)). |

### Limits that matter to an MSP

- **Listener only.** It binds a TCP port (`127.0.0.1:6901` by default on Windows and macOS). No relay or outbound mode.
- **One shared password per process**, also accepted as `?token=` (`login.rs`). No users, roles, expiry or audit.
- **Library surface is `run(args)`** (`lib.rs`). It owns the thread and calls `process::exit` on pipeline failures (`video.rs`). Embedding from Go is not practical; it is a sidecar or a fork.
- **No consent prompt, privacy screen, SAS, service mode or session enumeration** (searched the source).
- **Windows monitor selection is a startup flag.** Switching is [PR #105](https://github.com/tembo/voxl/pull/105); rotated displays stream sideways until [#106](https://github.com/tembo/voxl/pull/106).
- **All connected viewers drive input at once** ([#71](https://github.com/tembo/voxl/pull/71) open).
- **Secure desktop:** the capture, input and cursor threads call `OpenInputDesktop`, and capture re-follows after duplication is lost, so running as SYSTEM should show UAC and logon screens. The cursor thread follows only once. Untested (inference).
- **No "screen unavailable" notice** for minimized or disconnected RDP sessions, which Beacon had to add after real failures.

## 4. Feature comparison

Yes / Partial / No. "Beacon+" means the current engine with the recommended work.

| | Beacon today | Beacon+ | Voxl as-is | RustDesk (integrated) |
|---|---|---|---|---|
| Browser-only viewer | Yes | Yes | Yes | No (Pro web client) |
| H.264 | No | Yes | Yes | Yes |
| Hardware encode | No | Possible | No | Yes |
| Outbound only via Beacon relay | Yes | Yes | No | Outbound, via RustDesk servers |
| Beacon RBAC and audit per session | Yes | Yes | No | Install and password reveal only |
| UAC secure desktop | Yes | Yes | Untested | Yes (upstream) |
| Logon screen, unattended | Yes | Yes | Untested | Yes (upstream) |
| Ctrl+Alt+Del | Yes (console) | Yes | No | Yes (upstream) |
| RDS session picker | Yes | Yes | No | Partial (upstream) |
| Multi-monitor switch (Windows) | Yes | Yes | No | Yes |
| End-user consent | Yes | Yes | No | Not wired up |
| Clipboard both ways | No | Yes | Yes | Yes |
| File transfer | Whole machine | Whole machine | One folder | Yes |
| Audio | No | No | Yes | Yes |
| Linux / macOS | No | No | X11 / Yes | Yes (Beacon install is Windows only) |
| Maturity | Young, field-tested here | Same | Very young | Established |

RustDesk entries marked "upstream" were not verified in this review.

## 5. Integration feasibility

| Approach | Feasible | Assessment |
|---|---|---|
| Voxl as library | No | Rust-only `run(args)`, process exits. |
| Voxl as sidecar, Go bridge to relay | Partly | Helper dials the relay and pipes to Voxl's loopback `/ws`. Input and video would work. Files, recording and screenshot are HTTP and do not cross the relay. |
| Forked Voxl with outbound transport | Yes | Cleanest Voxl option, and Beacon then maintains a Rust fork of a fast-moving project. |
| Use only Voxl's web client | Partly | MIT TypeScript, but it derives URLs from `location` and speaks Voxl's protocol, so it needs a Voxl-protocol server. |
| Use only Voxl's server-side code | No for Go | Rust; would need FFI or CGO. Ideas port, code does not. |

The proposed split (Beacon owns auth, lifecycle, transport and audit; Voxl owns capture, encode and input) is **only practical as a fork**. The seam does not exist upstream: Voxl's transport, login, files and web client are part of the same server.

Other costs of any Voxl route:

- Build: `voxl.exe` needs a Windows runner with MSVC, vcpkg (x264, libyuv, Opus), LLVM and esbuild (`build.rs`, `ci.yml`). Today `scripts/publish-agent.mjs` cross-builds everything from one Linux machine.
- Endpoint: a second binary to sign, ship and exclude from Defender. Smart App Control already blocks unsigned releases.
- Security: a loopback port on a multi-user host, guarded by one password that must be passed by environment variable, not command line.

## 6. Proposed architecture

Keep the current topology. Change what travels inside RFB.

1. **Encoder interface in the helper.** If the client advertises encoding 50, send H.264; otherwise ZRLE as today.
2. **First encoder: Windows Media Foundation H.264** (system component, hardware transform where present, callable without CGO, no GPL library in the agent). Availability on Server and N editions is unverified.
3. **Wire format:** per rectangle `length`, `flags`, Annex-B payload. Send **one access unit with a single slice** per rectangle: noVNC treats each slice as a separate frame and keeps only the last.
4. **`ContinuousUpdates` + `Fence`** with a bounded in-flight window, following the idea in Voxl's `hub.rs`.
5. **Event-driven idle:** wait for DXGI dirty frames instead of answering empty updates; replace the 1 s polls with a push over the session (RFB message) or longer polls.
6. Later: layout-aware injection (`VkKeyScanExW` plus Unicode), remote-to-local clipboard.

Unchanged: Worker, relay, session auth, consent, Elevate, SAS, session picker, self-hosting steps. No Spirewick dependency.

## 7. Security and licensing

### Security

| Topic | Beacon today / Beacon+ | Voxl route |
|---|---|---|
| Authorization | Technician RBAC at session creation; per-session client, agent and report tokens (agent token added in #265) | Beacon's, plus a local Voxl password to manage |
| Expiry | Relay tokens are accepted for 15 minutes after creation, report tokens for 24 hours (added in #265; none at the reviewed commit) | Same |
| Tenant and endpoint isolation | Device and company matched at creation; one relay object per session | Same |
| Encryption | TLS on both legs; the relay sees plaintext. No end-to-end encryption. | Same |
| Audit | Session open is logged, including elevation. No end time or duration, no recording. | `/record` is not wired to Beacon |
| Supply chain | Go modules, noVNC | Adds a Rust crate tree, x264, libyuv, Opus |

A relay credential weakness found during this review was fixed separately in #265, independent of the Voxl decision.

### Licensing (not legal advice)

Verified:

- Beacon: AGPL-3.0 (`LICENSE`).
- Voxl source: MIT; README states a binary linking x264 is distributed under the GPL.
- x264: GPL version 2 or later, with a commercial license offered (external: [Debian copyright file](https://sources.debian.org/copyright/license/x264/2:0.160.3011+gitcde9a93-2.1)).
- noVNC decoder: MPL-2.0 (file header).
- Voxl's recommended build applies six patches to x264 (`patches/x264`); distributing that build means providing that source too.

My reading, to confirm with counsel:

- GPLv2-or-later can be taken as GPLv3, which AGPL-3.0 section 13 allows combining. License compatibility is not the blocker for an AGPL Beacon.
- A separate `voxl.exe` launched over a socket is likely aggregation, but whoever distributes it still owes corresponding source for it, including x264 and patches. Embedding it in the agent with `go:embed` does not remove that.
- Running GPL software as a hosted service is not distribution. Shipping agent binaries to customer endpoints is. Spirewick would carry the same obligations as any distributor.
- x264 would rule out any future non-GPL licensing of an agent that bundles it, short of buying x264's commercial license.
- Rust dependency licenses were **not** audited.

H.264 patents are separate from copyright and are not granted by MIT or GPL.

- Via Licensing Alliance runs the AVC pool; a secondary source reports the first 100,000 units a year royalty-free (external: [paper](https://www.wiseharbor.com/wp-content/uploads/2026/06/Mallinson-2026.06.02-Are-patent-pool-royalty-rates-FRAND.pdf), [program page](https://www.via-la.com/licensing-programs/avc-h-264/)). One secondary source says the last US pool patent expires 2027-11-29. Unverified.
- Alternatives: Media Foundation (encoder ships with Windows; the exact patent coverage for a third-party caller is unverified); Cisco OpenH264 (BSD source; royalty coverage only for Cisco's binary downloaded separately, with attribution and a user toggle, external: [license text](https://scancode-licensedb.aboutcode.org/cisco-avch264-patent.LICENSE)).

## 8. Performance, scalability and cost

### Performance

- Voxl's benchmarks (60 FPS, 13 to 98 ms median latency, 1.4 to 2.0 cores at 2560x1600) are **upstream claims** on a 16 vCPU Linux VM with Xvfb and patched x264. There are no Windows figures. Its noVNC row measures x11vnc, **not Beacon's server**.
- On 2 to 4 vCPU endpoints Voxl defaults to one encoder thread. Real CPU, memory and bandwidth on typical Windows clients are unknown for both engines.
- Software x264 competes with the user's workload; hardware encode avoids much of that.
- Both run over TCP, so packet loss stalls both.
- Browser support for H.264 needs WebCodecs on HTTPS; Beacon keeps ZRLE as the fallback.

### Cloudflare cost

Pricing (external, [Durable Objects pricing](https://developers.cloudflare.com/durable-objects/platform/pricing)): incoming WebSocket messages bill at 20:1; outgoing are free. Free plan 100,000 requests and 13,000 GB-s per day. Paid: 1M requests and 400,000 GB-s a month included, then $0.15 per million and $12.50 per million GB-s. Both Beacon's agent and browser legs are incoming to the relay. Beacon's relay stays active for the whole session.

Per session-hour, **estimated from code, not measured**:

| | Billed relay requests | Worker requests (polls) | GB-s |
|---|---|---|---|
| Beacon today, idle (upper bound; falls as RTT rises) | up to ~10,800 | up to ~7,200 | ~460 |
| Voxl-style, idle (4 messages/s) | ~720 | engine-independent | ~460 |
| Voxl-style, 60 FPS motion with input | ~33,000 | engine-independent | ~460 |

- Free plan: duration allows about 28 session-hours a day. Requests bind sooner: today's idle chatter allows roughly 9 session-hours a day at the upper bound, and the polls also spend the Worker request budget shared with check-ins.
- Paid: under $0.01 per session-hour. 400,000 GB-s covers about 870 session-hours a month.
- Concurrency: one relay object per session, so sessions scale independently. The limit is account quota.
- Bandwidth is not billed by the relay; it matters to the endpoint's uplink.
- Spirewick: same code; cost is negligible per tenant, and fixing idle chatter helps both.

## 9. Development effort (estimates)

One developer with AI assistance, including real-hardware testing, which has historically dominated this feature.

| Work | Estimate |
|---|---|
| Idle chatter and polling | 2 to 4 days |
| H.264 via Media Foundation + ContinuousUpdates | 2 to 4 weeks |
| Layout-aware keyboard + remote-to-local clipboard | 1 to 2 weeks |
| Voxl sidecar demo (video and input only) | 1 to 2 weeks |
| Voxl replacement to Windows parity (fork) | 6 to 10 weeks, then ongoing fork upkeep |
| RustDesk Phase 2b | 1 to 2 weeks |

### Approaches compared

| Approach | Gain | Cost and risk | Verdict |
|---|---|---|---|
| Keep as-is | None | Slow on WAN; wasteful when idle | No |
| Enhance with Voxl's **ideas** | Most of Voxl's video benefit | Moderate; Media Foundation in pure Go is fiddly | **Recommended** |
| Enhance with Voxl's **components** | Little: Rust does not drop into Go | FFI/CGO | No |
| Replace with Voxl | Better video, audio, Linux/macOS capture | Fork, lost MSP features, GPL binary, new toolchain | No for now |
| RustDesk | Mature performance and platforms | Native client, sessions outside Beacon | Keep as optional, per the existing design |
| Voxl and RustDesk | Little over RustDesk alone | Three engines to support | No |

## 10. Risks and blockers

Voxl:

- No outbound transport (blocker without a bridge or fork).
- Missing consent, SAS, Windows monitor switch, session targeting (blockers for parity).
- Young, single-maintainer-weighted, protocol and flags still moving.
- DXGI only; Beacon has seen machines where one capture method fails and the other works.
- Windows build pipeline and GPL source obligations.

Recommended path:

- Media Foundation encoder may be missing or poor on Server, N editions, VMs or RDP sessions. ZRLE fallback is mandatory.
- Screen text may look soft at 4:2:0, which Voxl handles with a sharpening pass; Beacon would need the same.
- Secure desktop switches must reset the encoder cleanly.

## 11. Proof of concept

**Time box: one week. Throwaway branch.**

1. Capture frames with the existing DXGI/GDI code, encode with Media Foundation, send as encoding 50 to the unchanged dashboard.
2. Add `ContinuousUpdates` only far enough to measure frame rate with real latency.
3. Test on: Windows 11 physical, a Windows Server 2022 VM with only a virtual display adapter, an RDP session, the logon screen and a UAC prompt, with 2 and 4 vCPUs.
4. Measure, against today's ZRLE on the same scripts (typing, scrolling a web page, dragging a window, idle): bytes sent, FPS at 5 ms and 80 ms RTT, input-to-display latency, helper CPU and memory, relay message count.
5. Optional, 1 to 2 days: run unmodified `voxl.exe` on the same machines over an SSH port forward as a reference ceiling. Evaluation use only; not integrated or distributed.

Proceed if H.264 cuts motion bandwidth by at least 3x, holds 20 FPS or better at 80 ms RTT, stays under about one core at 1080p on a 4 vCPU client, and the encoder works or falls back cleanly on every test machine. These thresholds are proposals.

Revisit Voxl if the encoder route fails and Voxl's numbers on the same hardware are clearly better, if Linux or macOS desktop control becomes a roadmap item, or in about six months if Voxl gains an embeddable transport and hardware encoding.

## 12. Recommendation

Do not take the dependency. Voxl solves "stream a sandbox desktop to a browser" well; Beacon's problem is "support a customer's Windows machine safely through Cloudflare", and Beacon already solves most of that. The meaningful technical advantage is H.264 with sensible flow control, which Beacon can get inside its existing protocol, viewer, relay and license position.

Order of work if this is picked up: idle chatter and polling, then the H.264 proof of concept (the relay fix is done, #265). Leave RustDesk as the optional native-client path.

## Assumptions and open questions

Assumptions: Windows is the only platform that needs desktop control now; Beacon stays AGPL-3.0; the free-tier-first rule in `SCALABILITY_DESIGN.md` applies.

Questions:

1. Is Linux or macOS desktop remote control on the roadmap, and when?
2. What is the actual complaint to solve: WAN responsiveness, image quality, endpoint CPU, or missing features (clipboard, audio)?
3. Does CodeNexus want to keep the option of non-AGPL or commercial licensing? That decides how much GPL components matter.
4. Is audio or session recording a real requirement?
5. Should RustDesk Phase 2b continue alongside this?

Unverified: all runtime behaviour of Voxl; Voxl on Windows Server, RDP and the secure desktop; Rust dependency licenses; current Via LA terms; Media Foundation coverage and availability.

Noticed in passing: the "Using Web Remote and Elevate" section of `SELF_HOSTING.md` still describes the removed administrator-credential Elevate and says the logon screen is not shown. Both are out of date.
