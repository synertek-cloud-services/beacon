# Company data

Architecture reference for Beacon, split out of the former `CLAUDE.md` so agents load it only when working on this area. Index: `AGENTS.md`.

## Custom Fields

Beacon's equivalent of Datto RMM's UDFs — reduced from Datto's 300 fixed pre-numbered slots to dynamic named fields.

### Tables
- `custom_fields` — `id`, `name`, `key` (identifier form, `''` = not yet script-referenceable, partial-unique), `sort_order`. Global — every field is visible on every device.
- `device_custom_field_values` — `(device_id, field_id)` composite PK, `value` (nullable), both FKs cascade.

### Scope decisions
Dynamic named fields (not Datto's fixed 300); manual entry only (no agent-write path exists); no Job/Policy targeting by field value (deferred — would need new filter logic in both `jobs.ts` and `alerts.ts`).

### Script variables (`CF_<KEY>`)
A component script references `${CF_<KEY>}`/`$env:CF_<KEY>`/`%CF_<KEY>%` with no per-component declaration. Resolution lives in `insertJobCommands` — `fetchCustomFieldVars` bulk-fetches every target device's values in one query, never injects an empty-string var for an unset value, merges as `{...cfVars, ...payload.variables}` (component's own declared variable wins on collision). No agent-side change — `run.go` already treats `commands.payload.variables` as an opaque flat map. **Rename guard, not a hard lock**: `PATCH .../custom-fields/:id` blocks a `key` change if any `components.script` still contains the literal `CF_<OLDKEY>` substring (plain JS `.includes()` scan, not SQL `LIKE` — key values contain `_`, which `LIKE` treats as a wildcard). Key format `^[A-Z_][A-Z0-9_]*$`.

### Worker / Dashboard
`worker/src/routes/admin/custom-fields.ts` — field-definition CRUD, **admin-only** (Settings-tier). `devices.ts` gains `GET/PATCH .../custom-fields[/:fieldId]` (technician). `CustomFieldsSettingsPage.vue` (admin) manages definitions with an auto-suggested Key column. `DeviceDetailPage.vue` gained a Custom Fields section (between Network and Security) with inline-editable values. `ComponentFormPage.vue` shows a discoverability hint listing available `CF_<KEY>`s under the script textarea.

## Dedicated Company Detail Page (issue #77)

`CompaniesPage.vue` is list-only (row click navigates to `/companies/:id`, matching this codebase's established "list only — row click navigates" convention). `CompanyDetailPage.vue` holds everything that used to be an inline expandable table row: Contacts/Locations/Tokens/Variables/Discovery as a **tab bar**, not `DeviceDetailPage.vue`'s scroll-spy continuous-page pattern (deliberate — 5 lightweight tabs vs. Device Detail's 13 heavier sections, and the tab UI already existed and was already known-good). Edit lives on the detail page's own topbar with its own modal; `CompaniesPage.vue`'s modal is create-only. A "Devices" row-action button on the list page and a "View Devices" topbar button on the detail page both preserve the old one-click shortcut to `/devices?company=<id>`. No new backend route — the detail page reuses the existing `GET /v1/admin/companies` list and finds the matching row client-side (cheap at self-hosted scale, same reasoning as other full-table-scan conveniences in this codebase).

## Company Variables / Secrets

Per-Company key/value config, referenceable from component scripts as `CV_<KEY>` — Cloudflare-Workers-variables/-secrets-style. Company-level only, no Location override.

### Table
`company_variables` (migration `0061`) — `id`, `company_id` FK cascade, `key`, `is_secret`, `value` (cleartext, only when `!is_secret`) or `value_ciphertext`/`value_nonce` (AES-GCM, only when `is_secret`), `description`. `UNIQUE(company_id, key)`. A secret's plaintext is never returned once saved — reads report `hasValue: boolean` instead.

### Resolution and access
`fetchCompanyVariables()` bulk-fetches and decrypts once per targeted-company set (not per device — a company variable's value is identical fleet-wide, unlike Custom Fields' genuinely per-device values), merged in `insertJobCommands` as `{...cvVars, ...cfVars, ...payload.variables}`. `worker/src/routes/admin/companies.ts`'s nested `/:id/variables` CRUD is **admin-only** even for non-secret values, since it's the same dispatch-time configuration namespace secrets live in. `CompaniesPage.vue`'s expand-row gained a 4th admin-only Variables tab (not rendered for non-admins at all).
