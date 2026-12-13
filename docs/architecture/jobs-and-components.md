# Components and job system

Architecture reference for Beacon, split out of the former `CLAUDE.md` so agents load it only when working on this area. Index: `AGENTS.md`.

## Components / Job System

Script/application library (`components`) + delivery mechanism (`jobs` → `commands`).

### Tables
- `components` — `type` (`script`|`application` — file-backed, executes via `msiexec`), `origin` (`custom`|`store`), `scope` (`global`|`company`, restricted via `component_companies` many-to-many — `company_id` itself is vestigial), `category` (shown as "Group"), `shell`/`script`/`timeout_seconds`, `post_conditions` (JSON array), `target_os`, `requires_admin` (bool, admin-only to set/clear — see below).
- `component_variables` — `name` (env-var identifier), `label`, `type` (`string`|`selection`|`boolean`|`date`), `options`, `default_value` (always a string, Datto's own convention), `required`, `sort_order`.
- `component_companies` — many-to-many `(component_id, company_id)`.
- `jobs`/`commands` — `jobs.component_ids` is a JSON array of `ComponentRef` (`{type:'library',...}` or `{type:'inline',...}`); `commands.payload` for `run_script` carries `variables`; `commands.warning` is set independently of `status` by post-conditions.

### ComStore
`origin='store'` components (seeded, migration `0020`) are read-only at the API layer. `POST /:id/clone` copies any component into a fresh `origin='custom'` row.

### Input variables
Full 4 types (String/Selection/Boolean/Date), prompted per-job via `ComponentVariablePrompt.vue` from two call sites (`JobFormPage.vue`, Quick Job on `DeviceDetailPage.vue`). All values pass through as strings. Resolution order server-side: supplied → `default_value` → (if required) a named 400.

### Post-conditions
`{id, stream, match_type, pattern, enabled}[]`, evaluated in `checkin.ts` at result-persist time (`worker/src/lib/postConditions.ts`) — sets `commands.warning`, never `status`.

### Scheduling
`POST /v1/admin/jobs` branches on `type`: `quick` dispatches immediately; `scheduled` inserts with zero commands, and the 2-min cron's `dispatchDueScheduledJobs` resolves target devices and dispatches **at that time**, not creation time (a job targeting "All Devices" today picks up a device enrolled tomorrow). `cancelExpiredScheduledJobs` flips a never-dispatched job to `cancelled` once `expires_at` passes. `insertJobCommands` is the one shared dispatch primitive both paths call — also where Custom Field (`CF_`) and Company Variable (`CV_`) script-variable resolution and the `requires_admin` gate all hook in (see their own sections).

### Dashboard
`ComponentsPage.vue` (list only, My Library/Browse Store tabs) → "Run as Job" pushes to `/jobs/new?components=`. `ComponentFormPage.vue` (full-page create/edit) uses a right-side "Add Company" flyout. `JobFormPage.vue` (`/jobs/new`) sections: Name, Components, Targets (Datto-style flyout: All Devices/Companies/Devices/Device Groups, OR'd), Schedule (Immediately/scheduled), Execution (System/Logged-in-user, see below). `JobDetailPage.vue` shows a flow diagram (Pending→Running→Successes/Warnings/Failures) and per-device command output.

### Execution context ("run as a logged in user")
`jobs.run_as_system` (default `true`) drives real execution. **v1 scope**: Windows only, console/active session only (not RDS fan-out — one `CommandResult` slot), PowerShell only — anything else fails the command with a clear `Stderr` message rather than silently falling back to SYSTEM. The script content is wrapped in a PowerShell redirect block (`& { <script> } 1> ... 2> ...`) rather than wiring raw stdout/stderr pipe handles across the token boundary, then invoked via `usersession.RunAsSession` instead of `exec.CommandContext`. Relies on `C:\Windows\Temp`'s default `BUILTIN\Users` ACL for the SYSTEM↔user handoff — a hardened/GPO-locked fleet stripping this fails loud, not silently. `RunAsSystem *bool` (pointer — nil defaults to `true`) on the payload. Invoked with `-ExecutionPolicy Bypass` at its two `-File` call sites (`run.go`, `run_as_user_windows.go`) — a real execution-policy bug (Windows client editions default PowerShell to `Restricted`, which blocks `-File` script loading) was found live; these two sites use `-ExecutionPolicy Bypass` since they don't have an encoded-command option available to them (unlike Web Remote's now-removed `launchElevatedShell`, which worked around the same class of bug with `-EncodedCommand` instead).

### Requires Admin to Run (migration `0069`)
`components.requires_admin` — only an admin may set/clear it (a technician's routine edit of an unrelated field is unaffected). Technicians still see admin-only components everywhere with an "Admin Only" badge, just can't select/run them. The one real enforcement point is `POST /v1/admin/jobs` (covers both the full Job page and Quick Job, which dispatches through the same endpoint) — 403s with the flagged component names before any device resolution.

### Application Components (migrations `0070`–`0071`, issue #91)
File-backed, Windows/MSI-only. Private `COMPONENT_FILES` R2 bucket — object keys never reach the dashboard or agent. `component_files` (per-file metadata) / `component_applications` (one-row installer settings: file, arguments, timeout, detection type/value). Upload is raw-binary with metadata in `X-File-*` headers, `Content-Length`-verified, 100MiB/file + 500MiB/component caps, duplicate names rejected. Dispatch inserts a `type: 'install_msi'` command plus one `component_file_downloads` grant row per file in the same atomic `db.batch()` — an agent can never receive the command before its file grants exist. **Download grants are short-lived and command-scoped**: only a SHA-256 hash of the token is stored; the grant is inserted already-expired and only becomes usable (2h window) once `checkin.ts` actually hands the command to the agent. `POST /v1/component-files/download` (agent-facing) requires both the device's long-lived credential *and* the short-lived per-file token. Detection (`msi_product_code` or `powershell`) runs before any download; a match short-circuits to `completed`. Installer arguments are `${CV_KEY}`/`${CF_KEY}`-expanded entirely agent-side, immediately before the `msiexec` call, so a secret-bearing argument never lands in the `commands.payload` row the worker/dashboard can read back. Always runs as the system account (400 if `run_as_system: false` is requested alongside an application ref). Verified end-to-end on real Windows hardware with an official 7-Zip MSI.

### Explicitly out of scope
Monitor-as-component-category (future `check_type` idea, separate work); component access Levels (redundant with 3-role RBAC — not the same as Requires Admin, which is about execution risk); email-on-job-completion (no email infra hook for this yet); full recurrence patterns beyond one scheduled run.
