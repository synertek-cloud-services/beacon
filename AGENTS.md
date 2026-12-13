# Beacon — Agent Instructions

Single instruction file for Claude Code, Codex and any other agent (there is no `CLAUDE.md`).

Beacon is an AGPL-3.0 self-hosted RMM monorepo:

- `agent/` — Go endpoint agent for Windows, macOS, and Linux.
- `worker/` — Cloudflare Worker (Hono, D1/Drizzle, Durable Objects).
- `dashboard/` — Vue 3/Vite administration SPA.
- `migrations/` — ordered D1 SQL migrations.
- `scripts/` — development and agent-release utilities.

## Start here

Before changing code, read the relevant sections of:

1. `STYLE.md` for UI and coding conventions.
2. `PROJECT_LOG.md` for current work, decisions, and known follow-ups.
3. The matching file under `docs/architecture/` (index below) for architecture, subsystem contracts, and detailed workflows.
4. `~/projects/estate/ESTATE.md` (private repo `synertek-cloud-services/estate`) before any deploy, Cloudflare or release question.

The architecture files are the detailed project reference. Do not duplicate their long status
history here; read only the files for the subsystem being changed.

Run `git status --short` before editing. Treat existing modified and untracked
files as user work unless their ownership is clear.

## Working agreement

For a feature or non-trivial fix:

1. Inspect the existing implementation and identify affected contracts.
2. Explain how it fits the architecture, files likely to change, pitfalls, and
   a scoped implementation plan.
3. Wait for user approval before editing.
4. Keep the implementation focused, incremental, and backward-compatible
   unless the user explicitly requests otherwise.

Preserve existing user changes. Do not make broad architectural rewrites,
unrelated formatting changes, or speculative features.

## Security and configuration

- Never print, commit, or place secrets in source, logs, chat, or example files.
  This includes `ADMIN_SECRET`, encryption keys, OAuth secrets, device tokens,
  and Ed25519 signing keys.
- Keep organization-specific `wrangler.toml` and dashboard environment files
  gitignored; update their `.example` templates when configuration changes.
- Treat `ADMIN_SECRET` as break-glass access. Preserve session-based RBAC and
  backend `requireUser` authorization checks; dashboard guards are not enough.
- Do not derive remote-session WebSocket origins from the incoming request.
  Use configured `WORKER_URL`.
- An isolated Application Components acceptance environment is intentionally
  retained for future validation. Its non-secret configuration is at
  `/tmp/beacon-application-acceptance/wrangler.toml`; its Worker URL is
  `https://beacon-application-acceptance-20260807.codenexus.workers.dev`.
  Do not delete, reset, replace, or deploy over those acceptance resources, or
  alter the STCSLT001 test enrollment, unless Jeremy explicitly requests it.
  Never record or reveal its enrollment token, Worker secrets, signing
  material, or other credentials.
- A persistent, standing sandbox deployment (`beacon-sandbox`) exists for
  real end-to-end testing (agent install/enrollment, Web Remote, etc.)
  without recreating a throwaway Worker/D1/R2 stack per session. See
  `docs/SANDBOX.md` for the full recipe, its non-secret config
  (`worker/wrangler.sandbox.toml`), and where its credentials live
  (`~/.beacon-sandbox-secrets`, gitignored by being outside the repo). Reuse
  it rather than provisioning a new one; only genuinely hourly-billed
  infrastructure (a test VM) needs prompt teardown after use.

## Backend, data, and agent invariants

- Schema changes require a new ordered SQL migration in `migrations/` and a
  matching hand update to `worker/src/db/schema.ts`.
- Do **not** run `make db-generate`: Drizzle's migration metadata is stale and
  it would create a bogus catch-up migration. For schema work, add the
  migration, hand-update `schema.ts`, run `make migrate-local`, then run the
  relevant type checks. Production releases run through `.github/workflows/release.yml`
  after a PR merges to `main`; do not manually migrate or deploy production
  unless the user explicitly requests a break-glass operational action.
- Preserve the agent pull model: enrollment obtains a device credential;
  check-ins carry metrics and prior results, then receive queued commands and
  monitoring assignments. Changes to this protocol normally affect worker
  types/routes and the Go agent together. New agent metric fields must remain
  optional so older agents can still check in.
- Preserve role boundaries: `readonly`, `technician`, and `admin`. Require the
  appropriate server-side role on every admin route. Do not add hand-rolled
  bearer-token comparisons; use `requireUser`.
- Register static Hono paths before parameterized paths that could capture them
  (for example, `/store` before `/:id`).
- For policies, components/jobs, audit, alerts, sessions, and authentication,
  follow the explicit data-model and behavior rules in the matching `docs/architecture/` files (policies-and-monitors, jobs-and-components, alerts, remote-shell, auth); these are
  product contracts, not merely implementation details.
- Do not present unavailable data or capabilities as implemented. Keep known
  gaps explicitly unavailable/disabled when that is the established product
  behavior.
- ComStore components are read-only; scheduled job targets resolve at dispatch
  time; session transport is an outbound agent connection through the generic
  Durable Object relay.

### Custom Fields

- Custom-field definitions are Settings configuration: admin-only. Per-device
  values are operational data: technician-editable.
- Keep field keys in the validated uppercase identifier format. At job dispatch,
  resolve device values as `CF_<KEY>` variables inside `insertJobCommands`; the
  agent already passes command variables through to the child-process
  environment and needs no protocol change.
- Do not bypass the component-script reference guard when renaming a key. A
  rename that would break a literal `CF_<OLDKEY>` reference must remain blocked
  until the affected scripts are updated.

### Device Groups and policy performance

- Device Groups are static, global, manually curated device collections—not
  dynamic filters or saved site groups. Keep the term "Device Groups" in the
  UI to avoid colliding with a component's organizational Group field.
- Group job targeting must deduplicate overlapping membership and target only
  approved devices. Scheduled jobs still resolve those targets at dispatch.

### Policy targeting and alert performance

- A policy's Targets can mix sites, individual devices, and Device Groups.
  Target kinds are ORed together; zero targets means unrestricted. OS/class
  filters remain a separate AND condition.
- `policies.scope` is derived display/filter metadata. Match policies against
  their target tables, not `scope` or the vestigial `company_id` column.
- The Policy Targets flyout visually reuses the Job target flyout, but its
  behavior differs: policies retain mixed target kinds, while Jobs remain
  single-kind-exclusive.
- Never query site, device, or group membership inside a per-device
  alert-evaluation loop. Prefetch target maps once per check-in or cron
  invocation. Reconcile orphaned alerts after narrowing a policy's targets or
  removing device-group membership; widening does not require reconciliation.
- When manually testing policy targeting, avoid a check type used by seeded
  global policies (such as `disk_space`), because same-check-type override
  logic can obscure the result. Use `ping` or `file_size` instead.

## Dashboard conventions

- Reuse established page, form, drawer, modal, and CSS patterns from nearby
  components. Intentional local markup/CSS duplication is acceptable where it
  is already the project convention.
- Use `reactive<Record<string, boolean>>` for expandable/selectable keyed UI
  state, not a mutable `Set`.
- Fetch independent data in parallel with `Promise.all`.
- Device detail is one continuous scrollable page with anchor navigation, not
  tabs or conditional section rendering. Follow the documented scroll-spy
  behavior when modifying it.
- For nested resources, keep additions and edits local on a new parent form and
  batch-POST them after creating the parent. With an existing parent ID,
  persist nested-resource changes immediately.
- Reuse the established right-side, searchable multi-select flyout from
  `STYLE.md` for selecting several related records; it stays open across
  add/remove actions and is intentionally duplicated locally per component.
- When adding a policy check type or changing jobs/components, follow the
  complete affected-file checklist in the matching `docs/architecture/` file rather than updating only the
  most visible UI or backend path.

## Validation and documentation

- Run the narrowest relevant checks first, then appropriate type/build checks:
  `cd worker && pnpm type-check`, `cd dashboard && pnpm build`, and relevant Go
  builds/tests for agent changes.
- For local full-stack testing, leave `VITE_API_URL` unset so Vite proxies
  `/v1` to the Worker. To exercise a local cron handler, call
  `http://localhost:8787/cdn-cgi/handler/scheduled`.
- Require end-to-end validation beyond type checking for protocol, auth, cron,
  WebSocket session, command-reporting, and agent self-update changes. If an
  environment prevents this, document the blocker and what was verified.
- Update `PROJECT_LOG.md` for user-visible shipped behavior, durable technical
  decisions, production incidents, or newly discovered follow-ups—not routine
  implementation details.
- In the handoff, state files changed, validation performed, and any remaining
  assumptions or limitations.

## Agent releases

Before releasing an agent, read the release process in `docs/architecture/architecture.md` (Agent release process) and use the
provided scripts. Publish assets before registration, keep signing material
private, and independently verify each hosted binary against its registered
Ed25519 signature. Successful registration alone is not sufficient evidence.

## Git hygiene

- Keep commits focused and avoid generated-file changes unless required.
- Do not add `Co-Authored-By`, Claude, Codex, or other AI attribution trailers.

## Estate map

Cross-repo facts (which GitHub org, Cloudflare account and deploy path each product uses)
live in the private repo `synertek-cloud-services/estate` (`ESTATE.md`). If this repo's
docs disagree with it, flag the disagreement instead of choosing a side. Never put account
IDs, tokens or secrets in docs.

## Architecture reference (read the file for the area you are changing)

- `docs/architecture/architecture.md` — Overall architecture, agent release process, database and backup, removed fast-poll
- `docs/architecture/auth.md` — Roles, requireUser, local auth, Entra ID SSO, remote-session WebSocket auth
- `docs/architecture/branding.md` — Host-configurable color themes, identity, seeded built-ins
- `docs/architecture/dashboards.md` — Widget library, grid engine, templates
- `docs/architecture/policies-and-monitors.md` — Two-tier policy/monitor system, policy targeting, device groups
- `docs/architecture/alerts.md` — Webhooks, email plugin architecture, recipients, rate limiting
- `docs/architecture/jobs-and-components.md` — ComStore, input variables, post-conditions, scheduling, run-as-user
- `docs/architecture/remote-shell.md` — Session architecture, agent protocol, dashboard modal, hosted relay
- `docs/architecture/web-remote.md` — RFB server, capture/injection, multi-monitor, session picker, Elevate, file transfer, consent
- `docs/architecture/rustdesk.md` — Settings, on-demand install pipeline, deferred work
- `docs/architecture/company-data.md` — Custom fields, company detail page, company variables/secrets
- `docs/architecture/network-discovery.md` — Architecture, tables, worker/agent, dashboard
- `docs/architecture/patch-and-software.md` — Patch management, winget software management, remote agent uninstall
- `docs/architecture/activity-and-reports.md` — Activity log, reports
- `docs/architecture/routes-and-ui.md` — Key backend routes, dashboard routes, sidebar, device detail page
- `docs/architecture/dashboard-patterns.md` — Vue/dashboard coding patterns
- `docs/architecture/icebox.md` — Deferred ideas

Root of each file: split verbatim from the former `CLAUDE.md`; in-file cross references to other areas point at these files.

# Project reference

Self-hosted RMM platform, originally built for Synertek Cloud Services (developed by CodeNexus), now open-sourced under AGPL-3.0. Monorepo: Go agent, Cloudflare Workers backend, Vue 3 dashboard. See `README.md` for the human-facing overview and self-hosting quick start — `AGENTS.md` and `docs/architecture/` are the AI-assistant-facing architecture/convention reference.

For current session-by-session status, recent decisions, and the full development history behind anything summarized here, see `PROJECT_LOG.md`. **These files state current architecture and behavior only — it is not a changelog.** When a feature below reads as settled, its "how we got here" (bugs found, real-hardware sagas, superseded designs) lives in PROJECT_LOG.md under the matching feature heading, not here.

**Terminology**: what the schema/API calls "Company" (`companies` table, `company_id` FK — renamed from `tenants`/`tenant_id`) is a client of the MSP running Beacon. "Location" (`company_locations`, née `tenant_locations`) is a lightweight address/contact sub-record under a Company — an office, not a scoping concept. Devices, Policies, Jobs, etc. all scope directly to **Company**, never Location. The many-to-many *targeting* tables (`policy_companies`, `component_companies`, `dashboard_companies`, `maintenance_policy_companies`, `patch_policy_companies`) and the "Add Company flyout" UI pattern built on them were renamed from `*_sites`/tenant-era names in a follow-on pass. `.sf-*`/`.tf-*` remain the CSS class *prefixes* for these flyouts (unrenamed — arbitrary, non-semantic short codes, not worth touching).

## Repository layout

```
agent/        Go agent (runs on managed endpoints)
worker/       Cloudflare Worker (Hono + D1)
dashboard/    Vue 3 + Vite SPA (Cloudflare Pages)
migrations/   D1 SQL migrations, sequential from 0000
scripts/      Utility scripts
Makefile      Top-level task runner
LICENSE       AGPL-3.0
README.md     Human-facing overview + self-hosting quick start
```

## Commands

### Worker (Cloudflare Worker)
```bash
make dev              # wrangler dev (local)
make deploy           # wrangler deploy (production)
make migrate-local    # apply pending migrations to local D1
make migrate-remote    # apply pending migrations to production D1
make db-generate      # regenerate Drizzle schema types
make type-check       # tsc --noEmit
```

### Dashboard (Vue 3 / Vite)
```bash
cd dashboard
pnpm dev              # local dev server on :5173
pnpm run build        # type-check + vite build
```
CI/CD: `.github/workflows/release.yml` runs after a PR merges to `main` and
releases in order: D1 migrations, Worker, dashboard Pages, health check. Pages
automatic production deployment must remain disabled so it cannot race ahead
of this workflow. Root dir: `dashboard`, build command: `pnpm run build`,
output: `dist`.

**Local full-stack testing gotchas**:
- `dashboard/vite.config.ts` already proxies `/v1` → `http://localhost:8787` — for local `pnpm dev` + `wrangler dev` testing, **don't** set `VITE_API_URL` (leave it unset so `api.ts`'s `baseUrl` stays `''`/relative). Setting it directly makes the browser issue cross-origin fetches the worker's CORS allowlist (hardcoded to exactly `http://localhost:5173`) will reject.
- To manually fire the cron locally (needed to test anything in `scheduled()`): `curl "http://localhost:8787/cdn-cgi/handler/scheduled"` against a plain `wrangler dev` — no `--test-scheduled` flag needed.
- A backgrounded `wrangler dev` from an earlier session can be left listening on 8787 while hung (accepts the TCP connection, never responds) — looks like "port busy" rather than "nothing's listening." Check `ss -ltnp | grep 8787` and kill the stale process tree first.
- **`cd dashboard && npx vue-tsc --noEmit` alone can silently check zero files and report false success** — `tsconfig.json` is a solution-style config (`"files": []` + `"references"`), and plain `--noEmit` doesn't reliably walk project references. Use `vue-tsc -b` (build mode, matching `package.json`'s own build script) — that's what actually type-checks. Clear `node_modules/.tmp/*.tsbuildinfo` first if results look suspicious.
- For real end-to-end testing against actual deployed infrastructure (agent enrollment, Web Remote, real-hardware VM tests) rather than local `wrangler dev`, a persistent standing sandbox deployment (`beacon-sandbox`) already exists — reuse it instead of provisioning a throwaway Worker/D1/R2 stack per session (Cloudflare bills per-use, not per-uptime, so there's no cost reason to tear it down between tests). See `docs/SANDBOX.md`.

### Agent (Go)
```bash
make build-agent-windows   # dist/agent-windows-amd64.exe
make build-agent-linux     # dist/agent-linux-amd64
make build-agent-darwin    # dist/agent-darwin-arm64
# or from agent/:
go build ./...
```

## Secrets — never commit these

| Secret | Where it lives |
|---|---|
| `ADMIN_SECRET` | `worker/.dev.vars` (gitignored) |
| `CONFIG_ENCRYPTION_KEY` | `worker/.dev.vars` (gitignored) — AES-GCM key (hex) encrypting SSO/email provider secrets at rest |
| `CLOUDFLARE_API_TOKEN` | direnv `.envrc` (gitignored) |
| Ed25519 private key (agent signing) | Password manager only |

`worker/.dev.vars` already has `ADMIN_SECRET="beacon-local-admin-secret"`, a `CONFIG_ENCRYPTION_KEY`, and `WORKER_URL="http://localhost:8787"` for local dev.

`ADMIN_SECRET` is compared via `worker/src/lib/auth.ts`'s `requireAdmin`/`timingSafeEqual` (hash-then-compare, not `===`) — reachable only through `requireUser` (see `docs/architecture/auth.md`) as the break-glass fallback path. Never add a new inline `auth === \`Bearer ${secret}\`` check; every route goes through `requireUser`.

## Self-hosting config (not secrets, but org-specific — gitignored with `.example` templates)

`worker/wrangler.toml` and `dashboard/.env.production` are gitignored (real values are Synertek's own domain/D1 database). Tracked `.example` counterparts hold placeholder values for self-hosters. `[[r2_buckets]]` (`LOGOS`, `COMPONENT_FILES`, `SESSION_FILES` bindings) needs R2 enabled on the account and each bucket created via `wrangler r2 bucket create <name>` before `wrangler deploy`/`--remote` migrations resolve them — local `wrangler dev` auto-emulates R2. `worker/wrangler.toml`'s `[vars]` block (`ALLOWED_ORIGIN`, `PAGES_PREVIEW_SUFFIX`) drives the CORS allowlist in `worker/src/index.ts` — don't hardcode a domain back into `index.ts`. `[vars]` also holds `WORKER_URL` (this worker's own public origin) — a deliberately configured value, not derived from the incoming request's URL, since a `[[routes]]` custom-domain block makes `c.req.url` reflect the production route even under `wrangler dev` (previously caused local remote-shell sessions to dial the real production worker — see PROJECT_LOG for the incident).

## Production URLs

| Service | URL |
|---|---|
| Worker API | `https://rmm-api.cloud.synertekcs.com` |
| Dashboard | `https://rmm.cloud.synertekcs.com` |
| Pages previews | `*.beacon-dashboard-6f4.pages.dev` |

## Hosted operators

`docs/HOSTED_OPERATOR_NOTES.md` lists what a control plane that provisions Beacon for customers (e.g. Spirewick) must change when Beacon changes — bindings, vars, migrations, scheduler behavior, WebSocket routes, Worker/dashboard version coupling. **Any PR that adds or alters one of those must add an entry there in the same PR**, newest first, because another agent (Codex) maintains the hosted side and reads that file, not this conversation.

## Tests and CI

`.github/workflows/ci.yml` runs on every pull request: Worker `type-check` + `vitest`, dashboard `vue-tsc -b`, and the agent's `go vet` / `go test` / Windows cross-build. (The release workflow only runs after a merge.) Worker tests (`pnpm --dir worker test`) use `@cloudflare/vitest-pool-workers` with a throwaway D1 that has every migration applied (`test/apply-migrations.ts`), so they run against the real schema and seeded default policies.

`worker/test/query-budget.test.ts` is the cost guardrail from `docs/SCALABILITY_DESIGN.md`: it counts D1 queries (the unit Cloudflare caps per invocation and the thing that blew the free-tier CPU limit) for an idle check-in (exactly 3 warm / 8 cold), asserts a check-in costs the same on a 1-device and a 150-device fleet, and runs the scheduled maintenance over 250 devices (past D1's 100-bound-parameter limit). The budgets are deliberately not padded: **a PR that adds a query to the check-in path must raise the number in that test**, which puts the cost in front of a reviewer. Don't loosen a budget just to make CI green.

## Feature Flags (migration `0087`)

Five opt-in switches for the features that spend Cloudflare free-tier budget — the design is `docs/SCALABILITY_DESIGN.md` and the product rule is "free-tier first, nothing paywalled": `discovery`, `application_components`, `webhooks`, `os_update_management`, `agent_monitors`. Stored as columns on the `host_settings` singleton, read through `worker/src/lib/features.ts` (`getFeatures`/`featureEnabled`, 60s per-isolate cache cleared on PATCH). **Fresh installs start with everything off; the migration turns everything on if the install already has devices**, so an existing deployment sees no change. A managed host (Spirewick) sets the `FEATURES_ALL=true` var to force every feature on and block edits. `GET /v1/admin/settings/features` (readonly) / `PATCH` (admin); dashboard page `/settings/features` (admin). Features that cost no budget (SSO, Branding, shared Dashboards) are deliberately not flagged. What "off" enforces, per flag (a gated API call returns 403 `{code:'feature_disabled', feature}`; the dashboard's `features.ts` store + `FeatureOffNotice` turn that into a notice):
- `discovery` — company discovery routes, and the cron skips `dispatchDueDiscoveryScans`.
- `webhooks` — `/v1/admin/webhooks` routes, and `fireWebhooks` returns early.
- `application_components` — file upload, installer settings, creating/changing a component to type application, cloning one, and dispatching a job that includes one.
- `os_update_management` — turning `manage_windows_update`/`manage_microsoft_update` on is blocked (re-sending an already-true value is allowed). **The cron sync is not skipped when off**: it runs with every device treated as uncovered, so anything already taken over is reverted and nothing new is taken over (the "never leave Windows' own updating disabled with no Beacon coverage" invariant), and never-evaluated devices get no first-time revert.
- `agent_monitors` (`file_size`/`ping`/`process`/`service`, `AGENT_MONITOR_TYPES`) — creating such a monitor is blocked, and check-in neither assigns them nor evaluates their results. `windows_update_drift` also uses the assign/measure/report path but belongs to `os_update_management`, not this flag.

## GitHub Project hygiene — move issues through the status flow as work happens

The Project's Status field is `Triage → Icebox/Backlog → Ready → In Progress →
In Review → Done` — this needs to actually reflect real state, not just get set
once at creation and left stale. A real housekeeping lapse: issues #77 and #78
were both fully shipped (see their own sections in `docs/architecture/`) but sat at `Icebox`,
open, for a long stretch after — nothing had ever moved them forward. Moving an
item to `Done` auto-closes its issue (confirmed live), so that's the only step
needed at the end, not a separate close call.

When work in a session corresponds to a tracked issue: move it to `In Progress`
when starting, `In Review` once a PR is open for it, and `Done` once that PR
merges (which closes the issue). Don't leave a real, finished piece of work
sitting at a stale earlier status for someone to notice and clean up later.

## Commit rules

- No `Co-Authored-By` or Claude attribution lines in commits
- Do not add AI-generated co-author footers

## License

AGPL-3.0 (see `LICENSE` — added via GitHub's license template picker, not generated inline, since generating the full license text in-session reliably trips the content filter).
