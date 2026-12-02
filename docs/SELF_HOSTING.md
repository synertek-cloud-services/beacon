# Self-hosting Beacon

This guide installs an independent Beacon instance on Cloudflare. It covers the
Worker API, D1 database, Durable Objects (the remote-session relay and the per-device instant-push hub), private R2 logo, application-file and session-file storage,
Pages dashboard, initial administrator, and first endpoint enrollment.

## Before you begin

Beacon is available as a technical beta. Before enrolling endpoints, read the
[beta platform support matrix](BETA_PLATFORM_SUPPORT.md) and
[beta diagnostics and support guide](BETA_SUPPORT.md). The current beta
baseline is published in [GitHub Releases](https://github.com/synertek-cloud-services/beacon/releases).

Do not place it on unmanaged production fleets until you have accepted the
documented beta limitations and completed your own backup, recovery, and
endpoint acceptance checks.

You need:

- A Cloudflare account with Workers, D1, Durable Objects, R2, and Pages enabled.
- Node.js 22, pnpm 10, Git, GNU Make, and Wrangler (installed by the Worker
  package).
- Go 1.22 or newer if you build agents locally.
- Two public origins: one for the Worker API and one for the dashboard. Custom
  domains are recommended, but `workers.dev` and `pages.dev` origins work.
- A password manager or equivalent secure store for all generated secrets.

Do not put organization-specific configuration or secrets in a public fork.
Beacon intentionally ignores `worker/wrangler.toml`, `worker/.dev.vars`,
`worker/.deploy.secrets`, and `dashboard/.env.production`.

## 1. Clone and install dependencies

```bash
git clone https://github.com/synertek-cloud-services/beacon.git
cd beacon
pnpm --dir worker install --frozen-lockfile
pnpm --dir dashboard install --frozen-lockfile
pnpm --dir worker exec wrangler login
```

Confirm Wrangler selected the intended Cloudflare account before creating any
resources.

## 2. Choose names and origins

Decide these values before editing configuration:

| Value | Example |
|---|---|
| Worker name | `beacon` |
| D1 database name | `beacon` |
| Private R2 logo bucket | `beacon-logos` |
| Private R2 application-file bucket | `beacon-component-files` |
| Private R2 session-file bucket | `beacon-session-files` |
| Worker/API origin | `https://beacon-api.example.com` |
| Pages project | `beacon-dashboard` |
| Dashboard origin | `https://beacon.example.com` |

`WORKER_URL` must be the Worker's own public origin. Do not derive it from a
request or set it to the dashboard origin; remote-shell WebSockets use it to
reach the session relay.

## 3. Create Cloudflare storage

From `worker/`:

```bash
npx wrangler d1 create beacon
npx wrangler r2 bucket create beacon-logos
npx wrangler r2 bucket create beacon-component-files
npx wrangler r2 bucket create beacon-session-files
```

The D1 command prints a database UUID. Copy `wrangler.toml.example` to
`wrangler.toml`, then replace:

- `account_id`
- D1 `database_name` and `database_id`
- all three R2 `bucket_name` values
- `ALLOWED_ORIGIN` with the final dashboard origin
- `WORKER_URL` with the final API origin
- `PAGES_PREVIEW_SUFFIX` with `.<pages-project>.pages.dev`
- the example custom-domain route

If using `workers.dev`, remove the `[[routes]]` block. After Cloudflare assigns
the Worker origin, put that exact HTTPS origin in `WORKER_URL` and redeploy.

All three R2 buckets remain private. Beacon serves branding logos and grants
application-file downloads through authorized Worker routes; none requires
an R2 public domain.

## 4. Prepare required secrets

Generate and store two independent values:

- `ADMIN_SECRET`: a high-entropy break-glass credential used only to bootstrap
  and recover administrator access. A 32-byte random value encoded as 64
  hexadecimal characters is easy to store safely in the dotenv deployment file.
- `CONFIG_ENCRYPTION_KEY`: exactly 32 random bytes encoded as 64 hexadecimal
  characters. It encrypts SSO client secrets, email-provider configuration,
  and company secrets that Beacon must later decrypt.

Losing `CONFIG_ENCRYPTION_KEY` makes those stored values unreadable. Replacing
it is not a password reset. Preserve both values according to the
[backup and recovery runbook](BACKUP_RECOVERY.md).

For the first deployment, create `worker/.deploy.secrets` in dotenv format:

```dotenv
ADMIN_SECRET=REPLACE_WITH_THE_BREAK_GLASS_SECRET
CONFIG_ENCRYPTION_KEY=REPLACE_WITH_THE_64_CHARACTER_HEX_KEY
```

Keep this file mode-restricted and outside backups that are not encrypted. It
is gitignored. Delete it after the deployment or retain it only in an approved
encrypted secret store.

## 5. Apply migrations and deploy the Worker

From the repository root:

```bash
make migrate-remote
cd worker
pnpm run type-check
npx wrangler deploy --secrets-file .deploy.secrets
```

Uploading code and secrets together prevents an initial public deployment with
missing break-glass authentication. The example Wrangler configuration declares
both secret names in comments but never their values. Verify both bindings in
Cloudflare before every later deployment; Wrangler preserves existing encrypted
secrets but this repository cannot validate their values.

Verify the public API without sending a credential:

```bash
curl --fail https://beacon-api.example.com/health
```

Also confirm the instant-push endpoint is live (it should answer `426`, "WebSocket
upgrade required", not `404`):

```bash
curl -i https://beacon-api.example.com/v1/agent/ws
```

`wrangler.toml.example` already declares the `DEVICE_HUB` Durable Object binding
and its `v2` migration. Keep both blocks when you copy it to `wrangler.toml`; see
[Instant push](#instant-push-and-optional-features) below for what they do and
what happens without them.

For later secret replacement, use `npx wrangler secret put NAME` and enter the
new value interactively. Do not place secret values directly in a command,
shell history, issue, log, or configuration file committed to Git.

## 6. Build and deploy the dashboard

Copy the dashboard environment example and set `VITE_API_URL` to the Worker
origin:

```bash
cp dashboard/.env.production.example dashboard/.env.production
pnpm --dir dashboard run build
cd worker
npx wrangler pages project create beacon-dashboard --production-branch main
npx wrangler pages deploy --cwd .. dashboard/dist --project-name beacon-dashboard --branch main
```

`--cwd ..` runs the Pages upload from the repository root. Without it,
Wrangler finds the Worker's `wrangler.toml`, warns that it lacks the
Pages-only `pages_build_output_dir` setting, and then ignores that file. The
upload still works, but avoiding the unrelated Worker configuration makes the
procedure and its output unambiguous.

Use the same Pages project name represented by `PAGES_PREVIEW_SUFFIX`. Attach a
custom dashboard domain in Cloudflare if desired. If the final dashboard origin
differs from `ALLOWED_ORIGIN`, update `worker/wrangler.toml` and redeploy the
Worker before attempting to sign in.

Beacon uses hash-based client routes, so direct navigation remains within the
single deployed SPA. For automated releases, use the repository's ordered
GitHub Actions workflow and disable competing automatic production Pages
deployments; see **Maintainer release automation** in the README.

## Instant push and optional features

Two things in Beacon are designed around Cloudflare's free plan.

**Instant push.** With the `DEVICE_HUB` binding and migration in place, each agent
(v0.4.1 or newer) keeps one idle WebSocket open to a small per-device Durable
Object. The Worker uses it to wake the agent the moment you open a remote session
or run a command, so the agent only needs to check in on its own every 4 minutes
instead of every minute. That cuts Worker requests and D1 writes by roughly 4x
and lets the free plan carry about 240 devices instead of about 68; the
[cost calculator](https://runbeacon.net/calculator) shows the numbers. If the
binding is missing, nothing breaks: `/v1/agent/ws` returns `404` and agents poll
every 60 seconds. If you already deployed an older `wrangler.toml`, add the
`DEVICE_HUB` binding and a second `[[migrations]]` block (`tag = "v2"`,
`new_sqlite_classes = ["DeviceHub"]`) from the example and redeploy. Do not edit
the existing `v1` migration.

**Optional features (Settings → Features).** Five features do extra work on every
check-in or scheduled run, so a fresh install starts with them off: Network
Discovery, Application Components, Webhooks, Windows and Microsoft Update
management, and agent-measured monitors (ping, process, service, file size).
Turn on what you need under **Settings → Features**. Nothing is locked or
paywalled; depending on how many devices you manage, enabling several may mean you
need Cloudflare's Workers Paid plan (about $5 per month). An install that already
had devices when it upgraded keeps everything on. A host that runs Beacon for
others can set the plain-text variable `FEATURES_ALL=true` to treat every feature
as on and lock the switches.

## 7. Bootstrap the first administrator

No normal user is seeded into a fresh database.

1. Open the dashboard and choose **Emergency administrator access**.
2. Enter `ADMIN_SECRET`. Beacon stores emergency access in browser session
   storage only; closing the browser clears it.
3. Open **Settings → Users** and create a local user with the `admin` role.
4. Sign out of emergency access and sign in with the new local account.
5. Store `ADMIN_SECRET` as break-glass recovery material rather than using it
   for routine administration.

Microsoft Entra ID SSO can be configured afterward. Its client secret is
encrypted with `CONFIG_ENCRYPTION_KEY`.

## 8. Create a company and enrollment token

From **Companies**:

1. Create the first company.
2. Decide whether newly enrolled devices require manual approval.
3. Create an enrollment token for that company.
4. Copy the raw token when shown; Beacon stores only its hash and cannot reveal
   it later.

The current service installer retains the enrollment token in service launch
configuration even after the device receives its own credential. Create a
single-purpose deployment token and revoke it promptly after the intended
devices enroll. Polished silent deployment and token handling are tracked in
[issue #87](https://github.com/synertek-cloud-services/beacon/issues/87).

## 9. Install an initial validation agent

Build development binaries from the checked-out source:

```bash
make build-agent-windows
make build-agent-linux
```

These Makefile targets are suitable for disposable installation validation,
not a production fleet or host-controlled release channel. For production
agents, complete section 10 first and install its published binaries instead.
Run installation from an elevated Administrator/root shell and substitute the
actual API origin and a newly-created enrollment token.

Windows:

```powershell
.\dist\agent-windows-amd64.exe install --server-url https://beacon-api.example.com --enroll-token TOKEN_FROM_DASHBOARD
```

Linux:

```bash
chmod +x ./dist/agent-linux-amd64
sudo ./dist/agent-linux-amd64 install --server-url https://beacon-api.example.com --enroll-token TOKEN_FROM_DASHBOARD
```

Beacon has macOS agent code, but the project does not yet have validated macOS
installation evidence or a supported macOS beta procedure. Do not deploy it to
macOS endpoints based on this guide.

The installer copies the binary into its system location and starts the Beacon
service. Approve the pending device in the dashboard when auto-approval is off,
then confirm that Last Seen and Last Audit advance.

On Windows, add Windows Defender exclusions for **both** Beacon
directories before relying on this device for anything — the install
directory (where the agent/tray/Web Remote binaries live) and the
separate `%PROGRAMDATA%\Beacon` directory (`credential.Dir()` — where
`credential.json` and `agent.log` live, a genuinely different path from
the install directory, easy to miss if you only exclude one):

```powershell
Add-MpPreference -ExclusionPath "C:\Program Files\Beacon"
Add-MpPreference -ExclusionPath "C:\ProgramData\Beacon"
```

Confirmed via real controlled tests, not just a plausible guess: excluding
only the install directory fixed Web Remote connecting (`beacon-screenshare.exe`
lives there) but left `agent.log` itself still silent across every
subsequent agent update, since that file lives under `%PROGRAMDATA%\Beacon`
instead, a path that was never excluded. `beacon-screenshare.exe` is an
unsigned binary doing real-time screen capture and keyboard/mouse
injection — exactly the behavior signature Defender's real-time behavioral
protection is built to interfere with, independent of whether it shows up
as a discrete "threat" in Windows Security's own history (it didn't, in
this case) — and the same interference plausibly extends to an RMM
agent's log writes more generally. Treat both exclusions as required for
Windows devices, not optional. See `CLAUDE.md`'s Web Remote section for
the fuller writeup, and why code-signing the release binaries (not yet
done) would be the more durable, per-device-exclusion-free fix.

**Windows Smart App Control can block the agent service from starting at
all after a self-update**, confirmed via a real device: after a self-update
swapped in a new agent binary, the Beacon RMM Agent service failed to
start with `Error 4551: An Application Control policy has blocked this
file`. Turning Smart App Control off (**Windows Security → App & browser
control → Smart App Control**) let the service start immediately,
confirming it as the cause. This is a materially worse failure than the
Defender exclusions above — the agent process doesn't run at all, so the
device stops checking in entirely and every command queued for it sits
stuck until someone fixes this by hand, at the keyboard, on that device;
there is no remote recovery path once this happens. Same underlying reason
as the Defender findings above: the agent's release binaries are Ed25519-signed
internally (verified by the agent itself before accepting an update) but not
Authenticode-signed, and every release is a brand-new file hash with zero
prior reputation — exactly what Smart App Control is designed to flag,
especially on a fresh or Insider-channel Windows build. If a target fleet
has Smart App Control enabled (check before deploying, not after a self-update
fails), turn it off, or expect updates to intermittently strand devices until
the release binaries are Authenticode-signed.

Plain `make build-agent-*` builds trust Beacon's upstream release key. A fresh
installation can use that public channel directly, or choose the
host-controlled alternative below. An agent cannot switch from one signing key
to another through a release signed only by the new key.

### Using Web Remote and Elevate

Web Remote is a zero-install, browser-based remote desktop — no client
software, no open inbound port on the endpoint, opened from a device's page
in the dashboard. It shows and controls the currently logged-in user's own
desktop session. When nobody is logged in, it shows the Windows sign-in
screen instead. On Windows Server, including RDS and AVD hosts with several
sessions, choose a session in the picker; choose Console to get the logon
screen.

**Elevate** gets a technician full administrator access on that session,
authenticated one of two ways, neither of which ever shows the logged-in
user (or the technician) a Windows UAC popup:

- If the logged-in user is already an administrator, Elevate uses their own
  existing admin rights directly (Windows' split-token mechanism), with no
  credentials needed at all.
- Otherwise — the common case, since most managed users are standard
  accounts — Elevate needs a real local (or domain) administrator
  credential for that machine. Configure `CV_LOCAL_ADMIN_USERNAME` /
  `CV_LOCAL_ADMIN_PASSWORD` as Company Variables/Secrets once per company to
  reuse automatically on every future Elevate click, or type a one-time
  username/password directly into the Elevate modal (never saved). Without
  either, Elevate has no way to proceed for a standard-user session — that's
  a real Windows limit, not a missing feature.

Once elevated, Beacon automatically opens a second window on the remote
desktop: an administrator PowerShell with a numbered menu of common admin
tools (Task Manager, Control Panel, Services, Device Manager, Event Viewer,
Disk Management, Programs and Features, Network Connections, System
Properties, File Explorer) so a technician doesn't need to already know the
exact command or MMC snap-in name for what they need. Anything launched from
that window — through the menu or by typing a command directly — inherits
the elevation automatically, with no further prompts. The toolbar's
keyboard-shortcut menu (Ctrl+Alt+Del, Task Manager, Alt+Tab, Alt+F4, and the
common Windows-key shortcuts) works the same whether or not the session is
elevated.

**What Elevate does not do**: it cannot see or click through Windows' own
UAC consent/credential dialog if one appears on its own — for example, the
logged-in end user launching an installer themselves, or a technician
right-clicking something on the visible desktop and choosing "Run as
Administrator" instead of using the admin PowerShell window Elevate already
opened. That dialog renders on a separate, access-restricted secure desktop
that a remote screen-capture tool structurally cannot reach without a much
larger, not-yet-built mechanism. Use the provided admin PowerShell window
for administrative tasks rather than the normal right-click path, which
still blocks on whoever is physically at the keyboard.

## 10. Use the upstream agent channel

The default Beacon agent release is one public, Ed25519-signed artifact per
platform. It is appropriate for a normal self-hosted installation and for a
hosted provider: the agent's server URL and enrollment token are supplied at
installation time, not compiled into the binary.

After deploying a fresh Worker, verify and register a published upstream
release with its empty agent catalog. This downloads each public artifact and
detached signature, verifies it against the agent's built-in upstream public
key, and only then writes the catalog rows:

```bash
export BEACON_WORKER_URL=https://beacon.example.com
export BEACON_ADMIN_SECRET
node scripts/bootstrap-upstream-agent-channel.mjs 0.3.2
unset BEACON_ADMIN_SECRET
```

The command defaults to `synertek-cloud-services/beacon`. Set
`BEACON_UPSTREAM_RELEASE_REPOSITORY=owner/public-beacon-repository` only when
using a compatible upstream release repository. It refuses an unsigned,
missing, invalidly signed, conflicting, or downgraded release.

This path deliberately does not make Beacon depend on a hosted service: the
release artifacts are public and a host still owns its Worker, database,
storage, credentials, and enrollment tokens. It also lets a hosting provider
use the same generic agent artifact for many isolated tenants.

## 11. Publish the host-controlled agent channel

Do this before installing production agents. You need an authenticated GitHub
CLI with release-write access to a **public** Beacon fork or repository. Agent
downloads are intentionally unauthenticated, so private GitHub release assets
cannot serve as the update channel.

Generate the signing key once, writing it outside the repository to an existing
secure directory:

```bash
cd agent
go run ./tools/keygen --out /secure/path/beacon-agent-signing.key
cd ..
```

The command refuses to overwrite an existing file. On Linux and macOS it
creates the file with mode `0600`, which the release script enforces. On
Windows, restrict the file's ACL to the release operator before use. The
command prints the non-secret public key, never the private key. Place the
private-key file and its encrypted backup in the same operational class as
`CONFIG_ENCRYPTION_KEY`; do not commit it, paste it into an issue, or allow it
into command output.

Prepare the release process environment through your shell or secret manager:

```bash
export BEACON_SIGNING_KEY_FILE=/secure/path/beacon-agent-signing.key
export BEACON_WORKER_URL=https://beacon-api.example.com
export BEACON_RELEASE_REPOSITORY=YOUR_GITHUB_OWNER/YOUR_DEPLOYMENT_AGENT_RELEASES
export BEACON_ADMIN_SECRET
node scripts/publish-agent.mjs 0.3.0
unset BEACON_ADMIN_SECRET
```

Set `BEACON_ADMIN_SECRET` without putting its value in the command or shell
history. `BEACON_RELEASE_REPOSITORY` is optional when `gh repo view` correctly
detects the intended deployment-specific repository from the checkout. Setting
it explicitly is required when releasing from the official Beacon source
checkout: host-controlled artifacts must not be attached to the official
Beacon release. A semantic prerelease version such as
`0.3.0-beta.1` is created as a GitHub prerelease.

For every supported platform, the script:

1. Derives the public half of the host-controlled Ed25519 key and embeds it in
   the agent at build time.
2. Builds the five platform binaries and publishes them to the selected GitHub
   release.
3. Refuses to sign if the private key does not match the public key supplied to
   the build.
4. Downloads the public release asset, requires an exact SHA-256 match, and
   verifies its Ed25519 signature before registering it.
5. Registers the verified metadata with the Worker and confirms the public
   version and download routes return that release and those exact bytes.

Published version assets are immutable. Re-running the same version may verify
byte-identical assets and skip identical current catalog entries, but the
script will not overwrite a different or incomplete existing release. It also
rejects a downgrade below the Worker's current platform version. Correct the
problem and publish a new semantic version instead. Each new release includes
a detached `.sig` file for every agent binary.

Beacon maintainers publish the shared upstream channel through the repository's
**Publish upstream agent release** GitHub Actions workflow. The workflow uses
the project-owned `BEACON_PROJECT_AGENT_SIGNING_KEY` repository secret, leaves
the agent's default trust key intact, and publishes only to the official Beacon
release repository. It does not contact or register a release with any Beacon
deployment. It is not a substitute for a deployment's host-controlled channel.

The older `BEACON_SIGNING_KEY` environment variable remains supported for
existing automation, but the restricted key file avoids repeatedly copying
private material between a password manager and a shell.

### Signing-key continuity

Every deployed agent permanently trusts the public key embedded when it was
built. Losing the corresponding private key means those agents cannot accept
another automatic update. Replacing or rotating it requires a planned
transition release signed by the currently trusted key; generating a new key
alone does not recover the channel. There is no automatic signing-key rotation
in the beta workflow.

Back up the signing key before fleet deployment and test restoration of that
backup according to the [backup and recovery runbook](BACKUP_RECOVERY.md).
Never run an initial fleet from plain upstream-key builds if the fleet is meant
to follow the host-controlled channel.

## 11. Installation checks

Before enrolling more endpoints, verify:

- `GET /health` succeeds on the Worker origin.
- The dashboard loads from its final origin without CORS errors.
- Emergency access works and a normal admin account can sign in.
- The default dashboard is present.
- A company and enrollment token can be created.
- A device can enroll, be approved, check in, and submit an audit.
- Each supported platform has a registered host-controlled agent release, and
  the release script completed its hosted-byte and Worker-route verification.
- Worker cron triggers are configured for `*/2 * * * *`.
- Remote Shell uses the configured Worker origin rather than another instance.
- No secret or organization-specific configuration file is tracked by Git.

Before enrolling production endpoints, complete and test the
[backup and recovery runbook](BACKUP_RECOVERY.md). It covers D1/R2 restoration,
secret and signing-key continuity, stale-command quarantine, Worker/Pages
rollback boundaries, and failed agent updates.

## Local development

Copy the local examples:

```bash
cp worker/wrangler.toml.example worker/wrangler.toml
cp worker/.dev.vars.example worker/.dev.vars
```

Replace the local placeholders, use a non-production `ADMIN_SECRET` and
`CONFIG_ENCRYPTION_KEY`, and keep `WORKER_URL=http://localhost:8787`. Then:

```bash
make migrate-local
make dev
```

In another terminal:

```bash
pnpm --dir dashboard dev
```

Leave `VITE_API_URL` unset locally. Vite proxies `/v1` to the Worker; setting an
absolute local API URL bypasses that proxy and can trigger CORS failures.
