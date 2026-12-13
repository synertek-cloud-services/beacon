# Policies, monitors, targeting, device groups

Architecture reference for Beacon, split out of the former `CLAUDE.md` so agents load it only when working on this area. Index: `AGENTS.md`.

## Two-Tier Policy / Monitor System

**policy → monitor** hierarchy. The old flat `alert_definitions` table is gone.

### Tables
- `policies` — scope (`global`/`company`, now derived — see Policy Targeting below), OS/class targeting (JSON arrays), enabled flag.
- `policy_monitors` — check_type, config (JSON, shape varies), alert_priority, sustained_minutes, check_interval_minutes, auto_resolve, auto_resolve_after_minutes, notify_webhook, notify_email.
- `alert_state` — per (device, policy_monitor): condition_first_seen, is_alerting, alerted_at, resolved_at, plus rate-limit fields (see `docs/architecture/alerts.md`).

`check_type` is bare `TEXT`, no `CHECK` constraint — a new check type is a TS-enum-only change (`schema.ts`, `routes/admin/policies.ts`'s `VALID_CHECK_TYPES`, `dashboard/src/api.ts`), no migration.

### Check types
Eleven check types across four evaluation shapes:

**A. Sampled, evaluated by the 2-minute cron against the metrics the last check-in stored in `devices.inventory`** (`evaluateCronAlerts`; devices silent for >5 min are skipped, the offline monitor covers them; `check_interval_minutes` is honored in 2-minute ticks) — deliberately not on the check-in request path, which has a 10ms CPU budget on the Workers free plan: `disk_space` (`{drive, threshold_type, threshold_value, min_disk_gb}`), `cpu_usage` (`{percent_max}`, `>=`), `memory_usage` (`{percent_max}`, `>=`), `av_status` (`{av_state}`, key `av_status:${av_state}` allows 3 sub-monitors per policy).

**B. Cron-evaluated (every 2 min), from `last_seen`**: `offline` (`{direction: 'offline'|'online', offline_after_seconds}` — offline = silent-past-threshold, online = continuously-checking-in-for-`sustained_minutes` with a 5-min presence grace).

**C. Agent-measured — "assign → measure → report"** (see below): `file_size`, `ping` (bundles all 3 Datto conditions in one monitor), `process`, `service` (Windows-only, `boot_delay_minutes` gates *assignment*, not evaluation, via `metrics.uptime_seconds`).

**D. Audit-evaluated (not check-in), event-driven**: `software` (`{name_pattern, mode: installed|uninstalled|version_changed}`, evaluated from `diffSoftware()` on every `POST /v1/audit`; never auto-resolves; `sustained_minutes` always `0` — fires on first detection), `windows_update_drift` (`{}`, no config — verifies `NoAutoUpdate==1` stays set once Beacon has taken AU management; only assigned when `devices.windowsUpdateManaged===true`, resolved unconditionally the instant management is reverted, see Patch Management).

### "Assign → measure → report" pattern
Used by `file_size`/`ping`/`process`/`service`/`windows_update_drift`. Mirrors the pre-existing `commands`/`pending_command_results` shape: `evaluateCheckinAlerts` (`worker/src/lib/alerts.ts`) pushes an assignment into the check-in *response* instead of evaluating; the agent dispatches one goroutine per assignment and sends results on the *next* check-in; the worker evaluates each category with its own `evaluate*Alerts` function, all calling shared `processAlertState`. `check_interval_minutes` throttles *assignment* itself (stateless: `Math.floor(now/60) % checkIntervalMinutes === 0`).

### Scope resolution
`resolveEffectiveMonitors` groups matched monitors **by check_type**: if any company-scoped policy has monitors of a given check_type for the device, its monitors entirely replace the global ones for that type — never merged monitor-by-monitor.

### Default global policies (seeded)
Antivirus Health (3 monitors), Disk Space (<10GB free, high/5m), Device Offline (30m, high), Memory Usage (≥90%, high/10m), CPU Usage (2-tier: 100%/critical + 95%/high), Windows Update Drift (15m interval, 30m sustained, auto-resolves 60m). `file_size`/`ping`/`process`/`service`/`software` have no seeded defaults.

## Device Groups

Static, manually-curated device collections — Datto's "Groups" half only, not its dynamic criteria-based "Filters."

### Tables
`device_groups` (`id`, `name`, `description`). `device_group_members` — `(group_id, device_id)` composite PK. `policy_groups` — `(policy_id, group_id)` composite PK, one of three OR'd policy-targeting dimensions (see Policy Targeting below).

### Job and Policy targeting
A 4th `resolveDevices()` branch in `jobs.ts` (`JOIN device_group_members`, `DISTINCT`). For policies, `deviceMatchesPolicy`/`matchMonitorsForDevice` take pre-fetched group-ID maps — **always fetched once per invocation by the caller, never per-device inside a loop**, since this runs on real hot paths (every check-in, the 2-min offline cron over the whole fleet).

### Worker / Dashboard
`worker/src/routes/admin/groups.ts` — CRUD + nested membership, `technician` for mutations (operational targeting infrastructure, not Settings-tier config). `GroupsPage.vue`/`GroupFormPage.vue` mirror the Components list/form pattern. `DevicesPage.vue` gained an "Add to Group" bulk action. `JobFormPage.vue`'s target flyout gained a `group` kind. Sidebar link lives in **Devices**, not Automation.

## Policy Targeting (Companies / Devices / Device Groups, migration `0032`)

One unified "Targets" flyout (reusing `JobFormPage.vue`'s `.tf-` pattern) replaced the old Scope seg-bar + single-company combobox + separate Device Groups picker. OS/Class targeting stays a separate, still-ANDed section.

**The one real behavioral fork from Job's flyout**: targeting is a heterogeneous **OR-list**, not single-kind-exclusive — a policy's Targets can mix a Company AND a Device AND a Device Group simultaneously, and a device qualifies if it matches *any* entry of *any* kind (confirmed against Datto's real documented "OR logic across multiple targets" behavior). Zero targets across all three tables = unrestricted.

### Tables
`policy_companies`/`policy_devices` (both composite PK, migration `0032`, mirroring the pre-existing `policy_groups`). `policies.scope` is now **derived**, not directly settable — recomputed by `recomputePolicyScope()` after every target-table mutation (`'global'` when 0 targets, `'company'` when 1+); purely a display/tab-filtering convenience, never read by the actual matching logic. `policies.company_id` is fully vestigial.

### Matching
`deviceMatchesPolicy` has no separate scope-vs-company AND-check anymore — that dimension folded into the OR-list, still ANDed with the OS/Class check. `fetchPolicyCompanyIds`/`fetchPolicyDeviceIds` follow the same fetch-once-per-invocation rule as the group-ID helpers.

**Testing gotcha**: don't use `disk_space` (or any check type a seeded global policy already uses) in a manual targeting test — the pre-existing same-check-type company-override dedup rule will interact with it and produce a confusing count. Use `ping`/`file_size`/etc. for a clean signal.
