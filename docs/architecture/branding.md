# Branding and themes

Architecture reference for Beacon, split out of the former `CLAUDE.md` so agents load it only when working on this area. Index: `AGENTS.md`.

## Branding (host-configurable color themes)

Host-level color theming — a self-hoster can rebrand Beacon's 16-token dark color system without a code change: built-in presets plus fully custom host-created palettes. Migrations `0033`–`0037`, `0045`, `0073`.

### Tables
- `branding_themes` — `id`, `name`, `source` (`'built_in'|'custom'`), `draft_tokens` (JSON, the 16 `ThemeKey`s), timestamps. `source='built_in'` rows are immutable at the API layer (`PATCH`/`DELETE` 403).
- `branding_theme_revisions` — `id` (`<theme_id>-v<revision>`), `theme_id` FK cascade, `revision`, `tokens` snapshot, `published_at`. Custom themes only.
- `branding_settings` — singleton (`id=1`), `active_theme_id` FK, `active_revision_id` FK **nullable** — set only when the active theme is custom (`NULL` for built-in, which has no revision concept).

### Draft / publish / revision lifecycle (custom themes only)
A custom theme has one freely-`PATCH`-editable **draft** and up to `MAX_PUBLISHED_REVISIONS = 5` immutable **published revisions**. `POST /:id/publish` snapshots the draft into a new revision, then prunes down to 5 — never pruning the currently-active revision even if it's aged out of the most-recent-5 window. Activating a theme (`POST /admin/revisions/:id/activate`) points at one specific revision, enabling rollback and keeping `GET /v1/branding/revisions/:id` safely `immutable`-cacheable.

### Token set
16 fixed keys (`worker/src/routes/branding.ts`'s `THEME_KEYS`, mirrored in `dashboard/src/theme.ts`): `canvas, surface, surfaceRaised, surfaceBrand, border, borderStrong, textPrimary, textMuted, textSubtle, textOnPrimary, primary, primaryHover, success, warning, danger, info`. Server-side `parseTokens()` requires all 16, strict `#rrggbb` hex, no partial-palette merge. `dashboard/src/style.css`'s `:root` tokens are a 1:1 rename to match (see STYLE.md's Design tokens table) — necessary because live re-theming overwrites these exact custom properties at runtime.

### Worker (`worker/src/routes/branding.ts`, mounted at `/v1/branding`)
- `GET /active` (public, `no-store`) — built-in: `{themeId, name, tokens}` directly; custom: `{revisionId, themeId, name, revision, publishedAt}`, tokens fetched via a second call.
- `GET /revisions/:id` (public, `immutable` cache) — a custom theme's real `tokens`.
- `GET/POST/PATCH/DELETE /admin/themes[/:id]`, `.../publish`, `.../activate` (built-ins only), `POST /admin/revisions/:id/activate` (custom only) — admin-only, matching Settings-tier role.
- Delete guard: a theme can't be deleted while active (409).

### Dashboard (`dashboard/src/theme.ts`, `dashboard/src/pages/BrandingSettingsPage.vue`)
`loadActiveTheme()` runs once before `createApp(App).mount()` — applies a hardcoded default synchronously first, then fetches `/v1/branding/active` (+ revision if needed) with a 2.5s `AbortController` timeout, swallowing failure silently. **Login must never be held hostage by branding.** `BrandingSettingsPage.vue` (`/settings/branding`, admin-only) previews a theme selection live against the whole running app (`watch(draft, ..., {flush:'sync'})`, not just a swatch); "Save Draft" persists without publishing, "Publish" snapshots+prunes, only Activate changes what other users see. Inline WCAG contrast warnings are advisory only.

### Seeded built-ins
Default (v2, from `0036`), Sentry-i, Cobalt2-i, SyntaxFM-i, Slate — complete, immutable 16-token palettes, labeled inspired-by/adapted-from rather than implying endorsement.

### Identity (product name + logo + support URL)
- `branding_identity` — singleton (`id=1`), separate from `branding_settings` (different concern/lifecycle). Columns: `product_name` (`''` = falls back to "Beacon"), `logo_key` (nullable R2 key), `support_url` (nullable), `updated_at`.
- First file-upload feature in this codebase — `LOGOS` R2 bucket. `POST /v1/branding/admin/logo` (admin) takes a raw binary body (`Content-Type` carries mime, allow-list `image/jpeg|png|gif|svg+xml`, 1MB cap). Writes a fresh `crypto.randomUUID()` key, updates `logo_key`, **then** deletes the previous R2 object — put-then-commit-then-delete-old, so a mid-failure never leaves zero valid logos.
- `GET /v1/branding/logo/:key` (public, `immutable`) streams the R2 object through. `GET /v1/branding/identity` (public, `no-store`) is the pointer.
- `dashboard/src/brand.ts` — a `reactive` singleton mirroring `auth.ts`'s shape, loaded pre-mount in parallel with `loadActiveTheme()`. Always sets both `productName`/`logoUrl` unconditionally (falling back to defaults when unset), not just when truthy — a cleared value must actually revert, not persist stale.
- Only a single Product Name field (no separate Company Name) — confirmed Beacon has exactly one real UI surface to drive.
- **Support URL** (migration `0073`, issue #90) — the tray's "Get Support" destination, used verbatim with zero query-param injection (no device_id/hostname/company appended). Deliberately delivered via the agent's own independent poll of the already-public `GET /v1/branding/identity` inside its 60s loop (`agent/internal/protocol/client.go`'s `BrandingIdentity()`, its own 30s-timeout client), **not** a `CheckInResponse` extension — `support_url` is one-way config with nothing to report back, the worst-fit case for that wire protocol per the standing rule above. `service.SetSupportURL()` mirrors `SetAgentVersion`'s package-level-state shape; `EnsureTrayRunning()` appends `--support-url=` per session, same eventually-consistent propagation as the agent version string. Server-side, `PATCH /v1/branding/admin/identity` rejects anything that doesn't parse as `new URL(...)` with an http(s) protocol — validated before storage since it's later shelled out as a literal `cmd /c start "" <url>` argument.
- Two static default-logo assets (`dashboard/public/`): `favicon.svg` is a full, self-contained app icon (baked-in background/glow) used as the literal browser favicon; `brand-mark.svg` is a transparent-background crop of just the flame, used everywhere a themed background box already exists (sidebar, login, SSO callback). If replaced, regenerate both.
