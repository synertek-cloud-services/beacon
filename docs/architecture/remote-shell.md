# Remote shell

Architecture reference for Beacon, split out of the former `CLAUDE.md` so agents load it only when working on this area. Index: `AGENTS.md`.

## Remote Shell / session system

### Architecture
`worker/src/durable-objects/session-relay.ts`'s `SessionRelay` DO is a fully generic, byte-agnostic bidirectional relay — forwards bytes between tagged `agent`/`client` WebSocket roles, one DO instance per session ID (`idFromName(sessionId)`), with zero shell/tunnel/screen-share protocol awareness. `worker/src/routes/sessions.ts`: `POST /v1/sessions` (technician) validates the device, generates a session ID + per-session client auth token, inserts a `sessions` row, queues `open_session` via the normal command-queue channel (picked up on the agent's next check-in, up to 60s). `GET /v1/sessions/:id/ws` upgrades and proxies to the DO. `sessions.sessionType` is plain `TEXT` (`'shell'|'tcp_tunnel'|'screen_share'`), no SQL `CHECK`. `sessions.status` exists in schema but is dead code (never transitioned past `pending`).

### Agent-side protocol (`shell.go`)
One persistent PTY-backed shell process per session. Binary WS frames carry raw PTY bytes both ways; text WS frames carry a small JSON control envelope (currently just `{type:'resize',cols,rows}`). Default shell: Unix picks `$SHELL`→`/bin/bash`→`/bin/sh`; Windows uses `powershell.exe`.

### Dashboard (`RemoteShellModal.vue`)
`@xterm/xterm` + `@xterm/addon-fit`. Opens a native `WebSocket`, shows "Connecting… up to 60 seconds" until the first message arrives. **The client must connect to the relay before the agent does** — RFB/shell's server speaks first and `SessionRelay` doesn't buffer a pre-attach message, so connecting the agent side first silently drops the opening handshake and both sides hang. Production ordering already matches this (browser connects immediately on `POST /v1/sessions`; agent attaches later).

### Hosted-relay status
Linux Remote Shell is confirmed Supported on real hardware — interactive command output, a real PTY child process, relay disconnect metadata, and confirmed PTY cleanup after modal close. Along the way, a real close-code bug was found and fixed: `ws.close()` with no code reports as reserved code `1005`, which the relay then tried to forward verbatim and threw — the dashboard now always closes with code `1000`, and the relay normalizes any other incoming code to `1000`/accepts only `1000` or `3000`–`4999` for peer propagation. Full incident history (an earlier apparent hosted-relay traffic-forwarding failure, later found non-reproducible and unrelated to this fix) is in PROJECT_LOG.

### Explicitly out of scope
File Manager, Task Manager, Service Manager, Registry Editor, Event Viewer, Screenshot-only, shutdown/restart, network device deploy/wake, in-session Quick Jobs, session history/audit UI — all reuse this same relay/auth plumbing when built. "Remote takeover" is now built — see `docs/architecture/web-remote.md`.
