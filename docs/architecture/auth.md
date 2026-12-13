# Auth system

Architecture reference for Beacon, split out of the former `CLAUDE.md` so agents load it only when working on this area. Index: `AGENTS.md`.

## Auth System

Multi-user auth: local accounts + Microsoft Entra ID SSO, global RBAC (no per-company scoping — Beacon's users are internal MSP staff).

### Roles
`admin` > `technician` > `readonly` (`worker/src/lib/auth.ts`'s `ROLE_RANK`/`roleAtLeast`). Convention: GET/list → `readonly`; routine mutations (approve device, run job, resolve alert, edit policy) → `technician`; identity, secrets, host-wide config, shared dashboards/branding, fleet agent-release registration → `admin` only. `docs/AUTHORIZATION.md` is the concise route-family matrix and redaction contract.

### `requireUser` (`worker/src/lib/auth.ts`)
Every `/v1/admin/*` and `/v1/sessions` route calls `requireUser(c.req.header('Authorization'), c.env, minRole)`. Accepts either `Bearer <ADMIN_SECRET>` (break-glass, synthetic admin identity, never surfaced in the UI) or `Bearer <session token>` (opaque random token, hashed and looked up in `user_sessions` joined to `users` — not a JWT, chosen so logout/disable/role-change take effect on the very next request with no denylist). `user_sessions.last_used_at` only bumps when stale by more than 5 minutes.

### Local auth routes (`worker/src/routes/auth.ts`)
`POST /v1/auth/login` (email+password, generic error either way), `POST /v1/auth/logout`, `GET /v1/auth/me`.

### Microsoft Entra ID SSO (`worker/src/lib/oidc.ts`, `worker/src/routes/auth-microsoft.ts`)
Admin maps one or more Entra security groups to a Beacon role via `/v1/admin/sso/providers` + nested `/group-mappings` (client secret AES-GCM-encrypted at rest — the one place a secret is decrypted back to plaintext, since it must be sent to Microsoft's token endpoint). PKCE + a `state` row in `sso_login_state` drives the redirect; the callback verifies the ID token via `jose`, then **always** calls Graph `GET /me/transitiveMemberOf` (not `/me/memberOf` — misses nested groups, the norm in real tenants) for group membership rather than the ID token's own `groups` claim (only populated below ~200 direct-membership groups anyway). Zero matching mappings rejects the login with no user created; multiple matches pick the highest-privilege role; role is re-resolved on every login. The callback hands the SPA a one-time exchange code via redirect (`POST /v1/auth/microsoft/exchange` trades it for the real token) so the session token never appears in a URL.

**Entra app registration**: redirect URI `<worker-url>/v1/auth/microsoft/callback`; two Graph permissions, both needing admin consent — `GroupMember.Read.All` (Delegated, login-time) and `Group.Read.All` (Application, used by the group-search feature below via client-credentials). `scripts/setup-entra-sso.mjs` automates this registration end to end (device-code sign-in via Azure CLI's well-known public client ID, then Graph calls for the app/permissions/service-principal/secret) short of the final admin-consent click, which it deliberately leaves as a printed one-click link rather than a scope this script grants itself — see that script's own header comment. Sign-in through app creation is cross-checked against Graph API docs but not yet exercised against a real tenant.

**Group search** (`GET /v1/admin/sso/providers/:id/groups?search=`, admin-only) — searches real Entra groups by display name via `getAppOnlyGraphToken()` (client-credentials) + Graph `/groups?$search=` (`ConsistencyLevel: eventual` header required). Falls back to manual Object ID entry if search fails.

Google Workspace is deferred (v2) but `sso_providers.type` and the group-mapping tables are provider-generic.

**Password hashing runtime limit**: `worker/src/lib/password.ts`'s PBKDF2 iteration count is capped at 100,000 — Cloudflare Workers' real edge `crypto.subtle` throws `NotSupportedError` above that, a limit that doesn't reproduce in local `wrangler dev`.

### Dashboard side
`dashboard/src/auth.ts` is a small `reactive` current-user singleton (no Pinia) — `loadCurrentUser()` calls `/v1/auth/me`, `hasRole(min)` gates nav/routes. `dashboard/src/api.ts`'s `request()` clears the token and hard-redirects to `/login` on any 401 outside a login attempt.

`App.vue` (the persistent root shell) fetches sidebar data (companies, pending-approval count, dashboards) once in `onMounted` — since it never remounts across client-side navigation, a `beacon:auth-changed` window event (dispatched by both login paths right after `saveToken`) re-triggers that fetch so the sidebar populates on a real login, not just a full page reload. Both login paths land on `/` (the home-dashboard redirect), not a hardcoded `/devices`.

### Remote-session WS auth
`worker/src/routes/sessions.ts`'s shell/tunnel/screen-share WebSocket authenticates **both legs** with their own per-session random tokens (hashed into `sessions.client_auth_hash` / `agent_auth_hash`), checked directly as a query param — not via `requireUser`, since technicians (who never hold `ADMIN_SECRET`) also open sessions. The agent's token travels inside the `ws_url` it dials verbatim. Both are accepted only for 15 minutes after creation, the screen-share `report_token` for 24 hours, and `SessionRelay` admits one socket per role. A command payload can carry credentials, so anything returning one to a user must go through `worker/src/lib/commandPayload.ts`.

### Login page (`dashboard/src/pages/LoginPage.vue`)
Adaptive: `GET /v1/auth/microsoft/available` decides whether to open into the Microsoft button or local email/password by default; either mode can switch to the other. **Emergency administrator access** is a third, de-emphasized mode reusing `requireUser`'s `ADMIN_SECRET` break-glass path with zero new backend surface (`verifyEmergencyAccess()` just calls `GET /v1/auth/me` with the secret and checks 200) — stored in `sessionStorage`, not `localStorage`, cleared on browser close, and mutually exclusive with the normal token (each save clears the other's storage key).
