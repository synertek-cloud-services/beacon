# Shared dashboards

Architecture reference for Beacon, split out of the former `CLAUDE.md` so agents load it only when working on this area. Index: `AGENTS.md`.

## Shared Dashboards

Host-wide, admin-configurable dashboards replacing the old fixed `OverviewPage` (migration `0039`).

### Tables
- `dashboards` — `id`, `name`, `sort_order`, `is_home` (bool, exactly one at a time — enforced procedurally: setting one clears every other row's flag in the same batch), timestamps.
- `dashboard_companies` — `(dashboard_id, company_id)` composite PK, cascade delete. Zero rows = unscoped (shows all companies).
- `dashboard_widgets` — `id`, `dashboard_id`, `type` (fixed `WIDGET_TYPES` set, bare TEXT — no migration needed to add one), `title` (nullable override), `config` (JSON), `grid_x/y/w/h` (12-column grid, `1<=w<=24` for `h` — raised from an original `12` cap once a real resize drag exposed the seeded template's own `h:14` widget already exceeding it).

### Templates
`TEMPLATES` (`blank`, `default` — 8 pre-arranged widgets) is an in-code constant copied into a fresh `dashboards` row on `POST /` — no template table/FK, a created dashboard is immediately independent. At least one dashboard must always exist; deleting the home dashboard promotes the next by `sort_order`.

### Routing and data fetching
`/` → `DashboardHomePage.vue` (redirect shim to the `isHome` dashboard, or the first). Real content lives at `/dashboards/:id`. `GET /v1/admin/dashboards/:id/data` calls `buildDashboardData()` once per dashboard (one batched query for every widget, `?company_id=` override wins over saved scope), refreshed client-side every 30s. Returns three top-level keys: `summary` (aggregate counts, including `by_patch_severity`), `alerts` (raw list, client-aggregated), and `devices: DashboardDeviceRow[]` (raw per-approved-device rows — `id, hostname, company_id, class, uptime_seconds, pending_reboot_required` — the shape `reboot_required`/`long_uptime` widgets need, since their per-widget-instance threshold config can't be pre-aggregated server-side).

### Widget library (V1, real data only)
`device_summary`, `online_offline`, `os_distribution`, `class_distribution`, `antivirus_status`, `offline_by_type`, `alerts_by_priority`, `recent_alerts`, `patches_by_severity`, `reboot_required`, `long_uptime`. The last two are single-stat tiles (not donuts) with a "Review →" link to `/devices?ids=<comma-separated ids>` — the widget's own exact client-computed match set, a reusable generic pattern any future single-stat widget can reuse. `long_uptime` is the first real consumer of `dashboard_widgets.config` (`PATCH .../widgets/:id`, admin-authenticated, loosely validated) via a gear-icon settings modal. Explicitly out of scope: M365 widgets (no integration), iframe/arbitrary-query/presentation/cycling widgets (RBAC and data stay inside Beacon).

### Grid engine: gridstack.js
Replaced a hand-rolled CSS Grid + native HTML5 drag system that had no collision detection/auto-compaction and couldn't resize height. `DashboardPage.vue` owns grid mechanics; `dashboard/src/components/DashWidget.vue` owns per-widget-type content rendering (gridstack-vue's `<GridStack :components="{...}">` maps type strings to real Vue components). Shared, independently-changing state (`data`, `editing`) is `provide`/`inject`ed rather than passed as gridstack node props (props only flow through gridstack's own lifecycle, not Vue reactivity). `options.children` **is** re-read on every `updateOptions()` call (`grid.load(children)` when non-empty) — `dashboard.value.widgets` must be kept in sync locally on every mutation (drag/resize/add/remove), not just server-persisted, or the very next unrelated options change (e.g. toggling edit mode) snaps everything back to stale positions. `cellHeight: 20` (not `8`, ported-then-corrected from the old CSS Grid system's `row-gap`-inclusive height model). Verified end-to-end via Playwright against local `wrangler dev`; `float` vs `float:true` gap behavior and mobile/narrow-viewport responsive columns are unresolved product-feel questions, not bugs.
