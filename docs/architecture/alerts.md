# Alert notifications

Architecture reference for Beacon, split out of the former `CLAUDE.md` so agents load it only when working on this area. Index: `AGENTS.md`.

## Alert Notifications

Global (hoster-level), not per-company. Two independent channels, both potentially fired from `processAlertState`'s 3 sites (2 triggered, 1 auto-resolved) — never from `reconcileOrphanedAlerts`/bulk-resolve paths.

### Per-monitor opt-in (migration `0047`)
The alert itself always fires and is always visible regardless of notification config. `policy_monitors.notify_webhook`/`notify_email` (both default `false`, including for existing monitors) gate `fireWebhooks`/`sendAlertEmails` independently — matches Datto RMM's real model (per-monitor on/off, recipients configured once globally).

### Webhooks
`webhook_endpoints` (`id`, `url`, `enabled`, `created_at`) — global, not per-company. `fireWebhooks()` POSTs `{event, timestamp, device_id, company_id, hostname, check_type, monitor_id, policy_id, config}` to every enabled row via `Promise.allSettled` (fire-and-forget, no retry). **Deliberately unsigned** — a receiver needing authenticity fronts the URL with something like Hookdeck itself.

### Email — plugin architecture (`worker/src/lib/email/`)
```
types.ts        EmailProvider interface + EmailMessage type
providers/       resend.ts, mailgun.ts, ses.ts — each owns its own auth/encoding
registry.ts      Record<ProviderType, EmailProvider>
index.ts         sendEmail(env, to[], subject, html, text, headers?) — the only export alerts.ts imports
```
SES's SigV4 signer (`providers/ses.ts`) is hand-rolled via `crypto.subtle` — the most fragile piece here, only provably correct against a real AWS key (a wrong-but-parseable signature and a correct one both get rejected against a fake key).

**Config storage**: singleton `email_settings` (`id=1`, mirrors `branding_identity`'s shape), one active provider at a time. `config_ciphertext`/`config_nonce` hold the whole provider-specific blob AES-GCM'd. **"Blank means keep existing" is enforced server-side, per-field** — `PATCH` decrypts existing config and merges key-by-key, treating an empty incoming string as "keep stored value," before re-encrypting. (A real production incident predated this: an SES edit that left Secret Access Key blank, trusting only the dashboard's placeholder text, silently wiped it.) Mailgun's Region stays a plain always-explicit toggle (no blank-capable UI state makes sense there).

### Recipients — two unioned sources
`users.receivesAlerts` (opt-in per Beacon account) + `notification_emails` (standalone addresses, no Beacon account) — `sendAlertEmails()` unions both, deduped, no-ops on zero recipients. Links back via `${ALLOWED_ORIGIN}/#/global/alerts/<alertStateId>`.

### PSA-ready email contract (issue #88)
Subject has a stable prefix across the whole open→resolved lifecycle (only a trailing `[Open]`/`[Resolved]` tag differs) so a PSA can correlate the two messages as one incident. Body is a labeled field block (Alert ID, Company, Device, Check Type, Priority, State, Opened/Resolved At, Dashboard link) — same order/fields in both states. `X-Beacon-{Alert-Id,Device-Id,Company-Id,Event,Priority,Schema-Version:1}` headers thread through `EmailMessage`/all three providers for programmatic PSA routing. `resolveAlertRecipients(db, companyId)` is the extracted recipient-union+company-name-lookup, shared by `sendAlertEmails` and the rate-limit meta-notification below. `POST /v1/admin/email-settings/test` (admin) sends a real test email directly to the requesting admin, bypassing the fire-and-forget fan-out, so a broken provider surfaces synchronously rather than only in a swallowed `console.error`.

### Rate limiting / circuit breaker for flapping monitors (issue #169, migration `0081`)
Scoped to the `alert_state` row (per device+monitor), not `policy_monitors` (which has no `deviceId` and is shared across every device a policy targets — muting there would silently kill notifications fleet-wide). Tripping the breaker only mutes the notification channel — `isAlerting`/dashboard visibility/evaluation are untouched. `manuallyResolveAlert()` is never rate-limited (a technician's deliberate action shouldn't be swallowed) and resets the counters; bulk-close paths (`reconcileOrphanedAlerts`/`resolveAllOpenAlerts`) leave them untouched. `RATE_LIMIT_WINDOW_SECONDS = 900` / `RATE_LIMIT_THRESHOLD = 10`, hardcoded — matches this codebase's "one fixed thing, not a builder" convention. `computeRateLimit(existing, now)` is a pure function: frozen while an existing mute is in the future, otherwise rolls the window and trips at >10. The one-time-per-trip meta-notification repeats every window a monitor keeps re-tripping it (~1 email/15min bound, confirmed with the user). Dashboard shows a self-expiring amber "Muted" badge on Global Alerts, Alert Detail, and Device Detail — no manual unmute, purely automatic.
