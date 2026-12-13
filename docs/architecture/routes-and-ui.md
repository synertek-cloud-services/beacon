# Routes and UI structure

Architecture reference for Beacon, split out of the former `CLAUDE.md` so agents load it only when working on this area. Index: `AGENTS.md`.

## Key backend routes

```
POST /v1/enroll                              Agent enrollment
POST /v1/check-in                            Agent heartbeat + command exchange
POST /v1/audit                               Agent inventory audit snapshot

GET  /v1/admin/summary                       Device counts by status/OS/class
GET  /v1/admin/companies                     List companies
GET/POST  /v1/admin/companies/:id/variables          Company Variables/Secrets CRUD
PATCH/DELETE /v1/admin/companies/:id/variables/:varId
GET/POST  /v1/admin/companies/:id/discovery          Network Discovery scan config
POST /v1/admin/companies/:id/discovery/scan-now      Manually trigger a scan immediately
GET  /v1/admin/companies/:id/discovered-devices      List devices found by scans
PATCH/DELETE /v1/admin/companies/:id/discovered-devices/:deviceId
GET  /v1/admin/devices                       List devices (filterable)
PATCH  /v1/admin/devices/:id                 Edit manually-entered metadata (warranty_expires_at)
POST /v1/admin/devices/:id/commands          Queue a command (run_script, reboot, run_audit, restart_agent,
                                              force_update, install_patches, uninstall_agent, manage_software,
                                              uninstall_software, list_remote_sessions, install_rustdesk)
GET  /v1/admin/devices/:id/commands          Last 50 direct commands for this device (jobId IS NULL)
GET  /v1/admin/devices/:id/rustdesk-password Reveal the device's decrypted RustDesk unattended password
GET  /v1/admin/alerts?status=active|all      Global alert state feed
GET  /v1/admin/alerts/:id                    Single alert detail (registered before /:id/resolve)
POST /v1/admin/alerts/:id/resolve            Manually resolve an alert
POST /v1/admin/alerts/:id/acknowledge        Acknowledge an alert

GET  /v1/admin/policies?scope=                List policies (monitors + companyIds/deviceIds/groupIds embedded)
POST /v1/admin/policies                      Create policy (supports clone_from=)
PATCH/DELETE  /v1/admin/policies/:id
GET/POST/PATCH/DELETE  /v1/admin/policies/:id/monitors[/:mid]
GET/POST  /v1/admin/policies/:id/{companies,devices,groups}[/:targetId]  DELETE removes a target

GET  /v1/admin/jobs                          List jobs (aggregate device stats, LIMIT 200)
GET  /v1/admin/jobs/:id                      Job detail with per-device command breakdown
POST /v1/admin/jobs                          Create job (technician) — quick dispatches now, scheduled waits for cron
DELETE /v1/admin/jobs/:id                    Retire job: cancel queued cmds, keep history
DELETE /v1/admin/jobs/:id/purge              Hard-delete job + all commands (admin only)

GET  /v1/admin/components?company_id=        Script/application component library
GET  /v1/admin/components/store              Browse ComStore (must be registered before GET /:id)
POST /v1/admin/components/:id/clone          Clone a component into a new origin='custom' one
GET/POST/PATCH/DELETE  /v1/admin/components/:id/variables[/:vid]
GET/POST/DELETE  /v1/admin/components/:id/companies[/:companyId]
POST/DELETE  /v1/admin/components/:id/files[/:fileId]     Application Component file upload/removal
PUT  /v1/admin/components/:id/application    Upsert installer/arguments/detection settings
POST /v1/component-files/download            Agent-facing: device credential + per-command grant → file bytes
POST /v1/rustdesk-installer/download         Agent-facing: same grant shape as above, for the pinned RustDesk installer
POST /v1/rustdesk-password/redeem            Agent-facing: one-time redemption of a device's generated unattended password

POST /v1/auth/login | POST /v1/auth/logout | GET /v1/auth/me
GET  /v1/auth/microsoft/{login,callback,available}
POST /v1/auth/microsoft/exchange             Trade one-time code for a session token

GET  /v1/branding/active                     Public, no-store: active theme pointer
GET  /v1/branding/revisions/:id              Public, immutable-cached: a custom revision's tokens
GET/POST/PATCH/DELETE  /v1/admin/branding/themes[/:id]
POST /v1/admin/branding/themes/:id/publish   Snapshot draft → new revision, prune past 5
POST /v1/admin/branding/themes/:id/activate  Activate a built-in theme
POST /v1/admin/branding/revisions/:id/activate  Activate a specific custom revision
GET  /v1/branding/identity                   Public, no-store: {productName, logoKey, supportUrl}
GET  /v1/branding/logo/:key                  Public, immutable-cached: raw logo bytes
PATCH  /v1/branding/admin/identity           Set product name / support URL
POST/DELETE  /v1/branding/admin/logo         Upload / remove logo (admin)

GET/POST  /v1/admin/users                    List / create local user
PATCH  /v1/admin/users/:id                   Update role/name/status
POST /v1/admin/users/:id/reset-password
DELETE /v1/admin/users/:id                   Soft-disable

GET/POST/PATCH/DELETE  /v1/admin/sso/providers[/:id]
GET/POST/DELETE  /v1/admin/sso/providers/:id/group-mappings[/:mid]
GET  /v1/admin/sso/providers/:id/groups?search=      Live Entra group search

GET/POST  /v1/admin/webhooks[/:id]           Global alert webhook CRUD (admin only)
GET  /v1/admin/email-settings                Active provider config (secret never returned)
PATCH  /v1/admin/email-settings
POST /v1/admin/email-settings/test           Send a real test email to the requesting admin
GET/POST/PATCH/DELETE  /v1/admin/notification-emails[/:id]

GET/PATCH  /v1/admin/rustdesk-settings       Global relay/rendezvous server config + pinned installer metadata (admin only)
POST /v1/admin/rustdesk-settings/admin/installer  Upload the pinned RustDesk installer (admin only)

GET/POST  /v1/admin/custom-fields[/:id]      Definition CRUD (admin only)
GET/PATCH  /v1/admin/devices/:id/custom-fields[/:fieldId]

GET/POST  /v1/admin/groups[/:id]
GET/POST  /v1/admin/groups/:id/members[/bulk]
DELETE /v1/admin/groups/:id/members/:deviceId

GET  /v1/admin/patches                       Fleet-wide distinct pending patches + approval status
PATCH  /v1/admin/patches/:updateId           Set/clear (status:'pending') fleet-wide approval

GET/POST/PATCH/DELETE  /v1/admin/patch-policies[/:id]
GET/POST/DELETE  /v1/admin/patch-policies/:id/{companies,devices,groups}[/:targetId]

POST /v1/sessions                            Open a remote session (shell, tcp_tunnel, screen_share)
GET  /v1/sessions/:id/ws?role=agent|client   WebSocket upgrade, proxied to SessionRelay DO
POST /v1/sessions/:id/consent                Agent-facing: report Accept/Decline/timeout (report-token auth)
GET  /v1/sessions/:id/consent                Technician-facing: poll the consent outcome

GET  /v1/admin/activity-log                  Server-side filtered + paginated audit log

GET  /v1/admin/reports/device-inventory      CSV export
GET  /v1/admin/reports/patch-compliance      CSV export
GET  /v1/admin/reports/alert-history         CSV export
```

## Dashboard routes

```
/                      DashboardHomePage  (redirect shim → /dashboards/:homeId)
/dashboards/:id        DashboardPage
/login                 LoginPage
/sso-callback          SsoCallbackPage
/devices               DevicesPage (?company=<id>) — list only
/devices/:id           DeviceDetailPage   (?section= for deep-linking)
/devices/:id/change-log DeviceChangeLogPage
/remote/:sessionId     WebRemotePage       (opened via window.open(), not a sidebar link)
/groups                GroupsPage
/groups/new, /groups/:id  GroupFormPage
/companies             CompaniesPage      (list only)
/companies/:id         CompanyDetailPage
/jobs                  JobsPage
/jobs/new              JobFormPage        (?components=id1,id2 pre-select)
/jobs/:id              JobDetailPage
/components            ComponentsPage
/components/new, /components/:id  ComponentFormPage
/global/alerts         GlobalAlertsPage (→ /global/alerts/:id)
/global/alerts/:id     AlertDetailPage
/global/policies       GlobalPoliciesPage
/global/policies/new, /global/policies/:id  PolicyFormPage
/global/patches         PatchesPage
/global/patch-policies      PatchPoliciesPage
/global/patch-policies/new, /global/patch-policies/:id  PatchPolicyFormPage
/global/activity        ActivityLogPage
/reports                ReportsPage
/settings/users         UsersPage (admin only)
/settings/users/new, /settings/users/:id  UserFormPage (admin only)
/settings/sso           SsoSettingsPage (admin only)
/settings/custom-fields CustomFieldsSettingsPage (admin only)
/settings/branding      BrandingSettingsPage (admin only)
/settings/notifications NotificationSettingsPage (admin only)
/settings/rustdesk      RustDeskSettingsPage (admin only)
```
Admin-only routes carry `meta: { minRole: 'admin' }`; the router guard redirects non-admins to `/`.

## Sidebar structure (App.vue)

- **Dashboards** section: one link per dashboard (live list)
- **Companies** section: "All Companies" + active-client block (from `?company=`)
- **Devices** section: Device Approvals, All, Device Groups
- **Global** section: Alerts, Policies, Maintenance Policies, Patches, Patch Policies, Activity Log, Reports
- **Automation** section: Jobs, Components
- **Settings** section (admin only): Users, Single Sign-On, Custom Fields, Branding, Notifications, RustDesk
- Resizable via drag handle (`localStorage: beacon-sidebar-w`), collapsible via a floating chevron (`beacon-sidebar-collapsed`) — not a topbar hamburger, see STYLE.md

## Device detail page (`dashboard/src/pages/DeviceDetailPage.vue`)

**One continuous scrollable page, not tabs** — explicit user correction ("it is still supposed to be one page. The links just make it quicker to navigate"). Nav order: **Summary → System → Command History → Alerts → Policies → Software → Patches → Services → Memory → Storage → Network → Custom Fields → Security**. All sections render simultaneously; the left-nav only scrolls/highlights, never hides content. Data is fetched eagerly once per device load (`Promise.all`), not lazily per-section.

**Command History** — surfaces `commands` (`jobId IS NULL`, last 50), reusing `JobDetailPage.vue`'s output-expansion pattern. Every direct-command action function refreshes it immediately after queuing; the page's existing 30s poll also refreshes it (a `queued`/`sent` row otherwise looked permanently stuck until a manual reload). Excludes Job-dispatched commands (those have full visibility on the Job's own detail page already).

**Identity header**: large hostname (22px/700) with the online/offline dot inline before it, OS icon on the right edge (Windows-only currently, a simple square-grid glyph, not a licensed logo).

**Summary section** — three columns (System/Identifiers/Activity), deliberately not duplicating System below. Company, Class, Enrolled/Device ID, Agent Version, AV status badge, Last seen, Last Reboot (derived: `lastSeen - uptime_seconds`), Last Audit, Uptime. Deliberately excludes anything with no real Beacon data behind it (M365 User, PSA Device ID, SNMP Credential, Patch Status summary badge) rather than faking values.

**System section** — Change Log button, then two columns: System (OS/Version/Display Ver./Install Type/Architecture/Domain/Last User/AV Product/Firewall/Warranty [the one editable field]/Services count) and Hardware (Manufacturer/Model/Motherboard/Serial/Processor/Cores/BIOS/Display Adapters). No RAM/disks/network here (those own sections).

**Memory / Storage / Network** — single-topic sections, no two-column grid. Network shows External IP (from `checkin.ts`'s `CF-Connecting-IP`) above the audit-sourced adapter list.

**Policies** — a plain Policy/Scope/Monitor-count table, click-through to the policy edit page (deliberately not a full per-monitor breakout).

**Change Log is a separate page** (`DeviceChangeLogPage.vue`, `/devices/:id/change-log`) — un-inlined once the inline section's lack of pagination/filtering became a real problem on `device_audit_changes`' unbounded growth.
