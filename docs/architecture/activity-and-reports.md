# Activity log and reports

Architecture reference for Beacon, split out of the former `CLAUDE.md` so agents load it only when working on this area. Index: `AGENTS.md`.

## Activity Log

Master audit log — accountability + fleet-wide operational visibility, researched against Datto RMM's real Activity Log. Purely a logging layer on top of the existing 3-tier RBAC, not an RBAC change.

### Two-layer instrumentation (migration `0058`)
**Layer 1** — generic `activityLogMiddleware` registered on five mount-prefix families (`/v1/admin/*`, `/v1/auth/*`, `/v1/sessions`+`/*`, `/v1/branding/*`) *before* `app.route()` mounts. After a successful mutating request, resolves the actor via a second `requireUser()` call, looks up `(method, c.req.routePath)` — read strictly *after* `await next()`, since Hono's `routePath` only reflects the terminal handler once dispatch has actually happened — in a ~90-entry fine-grained table, falling back to a ~24-entry prefix-default map so an unlisted route still logs *something*. A `c.set('activityLogWritten', true)` guard prevents double-logging when one request matches more than one registered prefix (the same double-registration `corsMiddleware` already has for `/v1/sessions`, harmless there but not for a DB insert). **Layer 2** — a handful of explicit `logActivity()` calls for mutations with no user-authenticated HTTP route (`POST /login` both outcomes, the Microsoft SSO callback, `processAlertState`'s three trigger points, scheduled Job/Patch-Policy dispatch).

### Schema and retention
`activity_log` — `actorType`/`actorId`/`actorLabel` (snapshot, survives user deletion), `category`/`action`/`entityType`/`entityId`/`companyId`, `method`/`path`, `details` (nullable JSON). **Deliberately no FK constraints** — must never cascade-delete or be blocked by a since-removed row. `entityId` is not name-snapshotted (a real per-entity-type resolution table was scoped out); the dashboard instead click-throughs to the real entity page via an `ENTITY_ROUTES` map. `pruneActivityLog()` deletes rows older than 180 days, throttled via a persisted `host_settings.activity_log_pruned_at` timestamp (not a stateless tick-bucket, so a missed cron tick can't skip a whole day).

### Dashboard
`GET /v1/admin/activity-log` does real server-side filtering + `LIMIT`/`OFFSET` pagination — the first genuinely unbounded, account-wide-forever table in this codebase (every other "unbounded" list is actually a capped client-side page over a server `LIMIT`).

## Reports

On-demand CSV exports, reduced from Datto's PDF+CSV+scheduling model: **CSV only** (Workers has no filesystem/Node APIs — a Workers-compatible PDF library would be new, real scope; `worker/src/lib/csv.ts` is a ~15-line RFC 4180 writer, not a dependency), **on-demand only, no scheduling/email delivery** (would need new cron dispatch infra plus attachment support the email provider architecture doesn't have). Three report types, each reusing a proven existing query shape: Device Inventory, Patch Compliance, Alert History. Software Inventory was considered and deferred (sparsest/largest candidate, real row-count concern). `worker/src/routes/admin/reports.ts` — three `readonly` GET routes returning `Content-Type: text/csv` + `Content-Disposition: attachment`. `ReportsPage.vue` (`/reports`) — a shared company filter, per-report Download CSV button, no in-dashboard preview. `api.ts`'s `downloadFile()` fetches with the auth header attached (a plain `<a href>` can't carry `Authorization`) and hands the resulting Blob to the browser via a synthetic `<a download>` + `URL.createObjectURL`, reading the real filename back out of `Content-Disposition`.
