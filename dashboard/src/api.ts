import { markFeatureOff } from './features';

const baseUrl = import.meta.env.VITE_API_URL ?? '';
import type { ThemeTokens } from './theme';

function token(): string {
  return sessionStorage.getItem('beacon_emergency_token') ?? localStorage.getItem('beacon_token') ?? '';
}

// Triggers a real browser download for an authenticated (Bearer-token) CSV
// endpoint -- a plain <a href> can't carry the Authorization header the way
// the public /v1/agent/download link (CompaniesPage.vue's install one-liner)
// gets away with, so this fetches the bytes directly and hands them to the
// browser via a synthetic anchor + object URL instead.
async function downloadFile(path: string, fallbackFilename: string): Promise<void> {
  const res = await fetch(`${baseUrl}${path}`, { headers: { 'Authorization': `Bearer ${token()}` } });
  if (!res.ok) {
    const text = await res.text().catch(() => res.statusText);
    throw new Error(`${res.status}: ${text}`);
  }
  const disposition = res.headers.get('Content-Disposition') ?? '';
  const match = /filename="([^"]+)"/.exec(disposition);
  const filename = match?.[1] ?? fallbackFilename;

  const blob = await res.blob();
  const url = URL.createObjectURL(blob);
  const a = document.createElement('a');
  a.href = url;
  a.download = filename;
  document.body.appendChild(a);
  a.click();
  a.remove();
  URL.revokeObjectURL(url);
}

async function uploadFile<T>(path: string, file: File): Promise<T> {
  const res = await fetch(`${baseUrl}${path}`, {
    method: 'POST',
    headers: { 'Authorization': `Bearer ${token()}`, 'Content-Type': file.type },
    body: file,
  });
  if (!res.ok) throw new Error(`${res.status}: ${await res.text().catch(() => res.statusText)}`);
  return res.json();
}

async function request<T>(method: string, path: string, body?: unknown, opts?: { skipAuthRedirect?: boolean }): Promise<T> {
  const res = await fetch(`${baseUrl}${path}`, {
    method,
    headers: {
      'Authorization': `Bearer ${token()}`,
      ...(body ? { 'Content-Type': 'application/json' } : {}),
    },
    ...(body ? { body: JSON.stringify(body) } : {}),
  });

  if (res.status === 401) {
    // A 401 outside of a login attempt means the session expired or was revoked —
    // clear it and bounce to /login rather than leaving the page in a broken state.
    if (!opts?.skipAuthRedirect) {
      localStorage.removeItem('beacon_token');
      sessionStorage.removeItem('beacon_emergency_token');
      window.location.hash = '#/login';
    }
    throw new Error('unauthorized');
  }
  if (!res.ok) {
    const text = await res.text().catch(() => res.statusText);
    let message = text;
    try {
      const parsed = JSON.parse(text);
      if (parsed && typeof parsed.error === 'string') message = parsed.error;
    } catch { /* not JSON, fall back to raw text */ }
    const err = new Error(`${res.status}: ${message}`);
    try {
      const parsed = JSON.parse(text);
      if (res.status === 403 && parsed?.code === 'feature_disabled') {
        // A switched-off feature (worker/src/lib/features.ts): remember it so
        // every page that gates on featureOn() reacts, whichever fetch saw it first.
        markFeatureOff(parsed.feature);
        Object.assign(err, { code: 'feature_disabled', feature: parsed.feature });
      }
    } catch { /* not JSON */ }
    throw err;
  }
  return res.json();
}

// ── Types ────────────────────────────────────────────────────

export interface Summary {
  total: number;
  approved: number;
  pending: number;
  revoked: number;
  online: number;
  offline: number;
  by_os: Record<string, number>;
  by_class: Record<string, number>;
  offline_by_class: Record<string, number>;
  by_av_status: Record<string, number>;
  by_patch_severity: Record<string, number>;
}

export type DashboardWidgetType =
  | 'device_summary' | 'online_offline' | 'os_distribution' | 'class_distribution'
  | 'antivirus_status' | 'offline_by_type' | 'alerts_by_priority' | 'recent_alerts'
  | 'patches_by_severity' | 'reboot_required' | 'long_uptime';

export interface DashboardWidget {
  id: string;
  type: DashboardWidgetType;
  title: string | null;
  config: string;
  x: number; y: number; w: number; h: number; sortOrder: number;
}

// A raw per-device list (mirrors AlertState's own raw-row casing) -- the
// widget component filters this client-side using its own config, since
// Long Uptime's threshold/servers-only is a per-widget-instance value that
// can't be pre-aggregated into Summary the way by_patch_severity is.
export interface DashboardDeviceRow {
  id: string; hostname: string | null; company_id: string;
  class: string; uptime_seconds: number | null; pending_reboot_required: boolean;
}

export interface Dashboard {
  id: string;
  name: string;
  sortOrder: number;
  isHome: boolean;
  createdAt: number;
  updatedAt: number;
}

export interface DashboardDetail extends Dashboard {
  companyIds: string[];
  widgets: DashboardWidget[];
}

export interface DashboardData { summary: Summary; alerts: AlertState[]; devices: DashboardDeviceRow[] }

export interface Address {
  street?: string;
  city?: string;
  state?: string;
  zip?: string;
  country?: string;
}

export interface Company {
  id: string;
  name: string;
  autoApproveDefault: boolean;
  privacyModeDefault: boolean;
  // Blanket opt-out from Patch Policy coverage (and Windows Update
  // Management takeover) -- for a company managing Windows Update its own
  // way (WSUS, etc.). See CLAUDE.md's Patch Management section.
  patchManagementExcluded: boolean;
  // Default for whether a Web Remote session requires end-user Accept/
  // Decline before it connects — see devices.remoteAccessConsentOverride
  // for the per-device override. See CLAUDE.md's Web Remote section
  // (issue #86).
  remoteAccessConsentRequired: boolean;
  // Opt-in for the RustDesk "Full Remote Control" tier -- an additional
  // remote tool alongside Web Remote/Remote Shell. No per-device override.
  rustdeskEnabled: boolean;
  status: 'active' | 'suspended';
  createdAt: number;
  deviceCount: number;
  website: string | null;
  notes: string | null;
  primaryContactName: string | null;
  primaryContactEmail: string | null;
}

export interface CompanyContact {
  id: string;
  companyId: string;
  name: string;
  title: string | null;
  email: string | null;
  phone: string | null;
  isPrimary: boolean;
  createdAt: number;
}

export interface CompanyLocation {
  id: string;
  companyId: string;
  name: string;
  isPrimary: boolean;
  street: string | null;
  city: string | null;
  state: string | null;
  zip: string | null;
  country: string | null;
  createdAt: number;
}

export interface CompanyVariable {
  id: string;
  companyId: string;
  key: string;
  isSecret: boolean;
  // Plain-variable value, present only when !isSecret — a secret's plaintext
  // is never returned by the API once saved.
  value?: string | null;
  hasValue: boolean;
  description: string | null;
  createdAt: number;
  updatedAt: number;
}

export interface NetworkDiscoveryConfig {
  id: string;
  companyId: string;
  probeDeviceId: string;
  enabled: boolean;
  cidrRanges: string[];
  scanIntervalMinutes: number;
  lastScannedAt: number | null;
  // Credentialed Network Discovery (issue #78) -- per-company opt-in
  // toggles only; credentials live in Company Variables under a fixed
  // key-name convention (CV_SNMP_COMMUNITY, CV_SSH_USERNAME,
  // CV_SSH_PASSWORD), not here.
  snmpEnabled: boolean;
  sshEnabled: boolean;
  createdAt: number;
  updatedAt: number;
}

export interface DiscoveredDevice {
  id: string;
  companyId: string;
  ipAddress: string;
  macAddress: string | null;
  hostname: string | null;
  firstSeenAt: number;
  lastSeenAt: number;
  timesSeen: number;
  dismissed: boolean;
  // Credentialed Network Discovery (issue #78) -- all nullable, only set
  // once a probe actually finds something.
  openPorts: number[] | null;
  snmpSysDescr: string | null;
  snmpSysName: string | null;
  sshBanner: string | null;
  sshOsInfo: string | null;
}

export interface EnrollmentToken {
  id: string;
  companyId: string;
  autoApprove: boolean | null;
  maxUses: number | null;
  useCount: number;
  expiresAt: number | null;
  revokedAt: number | null;
  createdAt: number;
  createdBy: string;
}

export type DeviceStatus = 'pending' | 'approved' | 'revoked';

export type ComponentVariableType = 'string' | 'selection' | 'boolean' | 'date';

export interface ComponentVariableOption {
  label: string;
  value: string;
}

export interface ComponentVariable {
  id: string;
  componentId: string;
  name: string;
  label: string;
  type: ComponentVariableType;
  options: ComponentVariableOption[] | null;
  defaultValue: string | null;
  description: string | null;
  required: boolean;
  sortOrder: number;
  createdAt: number;
}

export interface PostCondition {
  id: string;
  stream: 'stdout' | 'stderr' | 'both';
  match_type: 'contains' | 'regex';
  pattern: string;
  enabled: boolean;
}

export interface ComponentCompany {
  companyId: string;
  name: string;
}

export interface ComponentFile {
  id: string;
  componentId: string;
  originalName: string;
  sha256: string;
  sizeBytes: number;
  contentType: string | null;
  architecture: 'amd64' | null;
  createdAt: number;
}

export interface ComponentApplication {
  componentId: string;
  installerFileId: string;
  installerArguments: string[];
  timeoutSeconds: number;
  detectionType: 'none' | 'msi_product_code' | 'powershell';
  detectionValue: string | null;
  architecture: 'amd64';
  createdAt: number;
  updatedAt: number;
}

export interface Component {
  id: string;
  name: string;
  description: string | null;
  category: string | null; // freeform organizational tag — shown in the UI as "Group"
  type: 'script' | 'application';
  origin: 'custom' | 'store';
  scope: 'global' | 'company'; // "Companies" scoping — 'company' means restricted to `companies` below (a real multi-company list, not a single company)
  companies: ComponentCompany[];
  files: ComponentFile[];
  application: ComponentApplication | null;
  shell: string;
  script: string;
  timeoutSeconds: number;
  postConditions: PostCondition[];
  targetOs: string | null; // null = all platforms; 'windows'|'linux'|'darwin' = OS-specific
  variables: ComponentVariable[];
  // Only an admin may include this component in a Job (Quick Job included)
  // or change this flag itself — see CLAUDE.md's Components/Job System.
  requiresAdmin: boolean;
  createdAt: number;
  updatedAt: number;
}

export type ComponentRef =
  | { type: 'library'; component_id: string; order: number; variable_values?: Record<string, string> }
  | { type: 'inline'; shell: string; script: string; timeout_seconds?: number; order: number };

export interface JobDeviceStats {
  queued: number;
  sent: number;
  completed: number;
  failed: number;
  expired: number;
}

export interface Job {
  id: string;
  name: string;
  description: string | null;
  type: 'quick' | 'scheduled';
  status: 'active' | 'completed' | 'cancelled';
  componentIds: string;  // JSON
  targetType: string;
  targetIds: string;     // JSON
  runAsSystem: boolean;
  scheduledAt: number | null;
  expiresAt: number | null;
  createdAt: number;
  createdBy: string | null;
  deviceCount: number;
  deviceStats: JobDeviceStats;
}

export interface JobDeviceCommand {
  id: string;
  componentId: string | null;
  componentName: string | null;
  componentOrder: number;
  status: 'queued' | 'sent' | 'completed' | 'failed' | 'expired';
  result: string | null;
  warning: boolean;
  createdAt: number;
  completedAt: number | null;
}

export interface JobDevice {
  deviceId: string;
  hostname: string | null;
  osType: string | null;
  companyName: string;
  commands: JobDeviceCommand[];
}

export interface JobDetail extends Job {
  devices: JobDevice[];
}

export interface DeviceCommand {
  id: string;
  deviceId: string;
  companyId: string;
  type: string;
  payload: string; // JSON
  status: 'queued' | 'sent' | 'completed' | 'failed';
  result: string | null; // JSON: { stdout, stderr, exit_code }
  createdAt: number;
  completedAt: number | null;
}

// One entry from GET /v1/sessions/:id/displays -- reported by the
// per-session beacon-screenshare.exe helper, see worker/src/routes/sessions.ts.
export interface SessionDisplay {
  device_name: string;
  index: number;
  primary: boolean;
  width: number;
  height: number;
  x: number;
  y: number;
}

export interface SessionFileEntry {
  name: string;
  is_dir: boolean;
  size_bytes: number;
  modified_at: number;
  /** Friendly name for a quick-access shortcut; `name` is then a full path. */
  label?: string;
}

export interface ActivityLogEntry {
  id: string;
  createdAt: number;
  actorType: 'user' | 'system' | 'break-glass';
  actorId: string | null;
  actorLabel: string | null;
  category: string;
  action: string;
  entityType: string | null;
  entityId: string | null;
  companyId: string | null;
  method: string;
  path: string | null;
  details: string | null; // JSON
}

export interface ActivityLogFilters {
  company_id?: string;
  actor_id?: string;
  category?: string;
  entity_type?: string;
  entity_id?: string;
  from?: number;
  to?: number;
  limit?: number;
  offset?: number;
}

// ── Monitor / Alert types ────────────────────────────────────

export type CheckType     = 'disk_space' | 'offline' | 'cpu_usage' | 'memory_usage' | 'av_status' | 'file_size' | 'ping' | 'process' | 'service' | 'software' | 'windows_update_drift';
export type AlertPriority = 'critical' | 'high' | 'moderate' | 'low';

export interface PolicyMonitor {
  id:                      string;
  policyId:                string;
  checkType:               CheckType;
  enabled:                 boolean;
  config:                  string; // JSON
  alertPriority:           AlertPriority;
  sustainedMinutes:        number;
  checkIntervalMinutes:    number;
  autoResolve:             boolean;
  autoResolveAfterMinutes: number;
  notifyWebhook:           boolean;
  notifyEmail:             boolean;
  createdAt:               number;
}

export interface Policy {
  id:          string;
  name:        string;
  description: string | null;
  // Derived (migration 0032), not directly user-set — 'global' when the
  // policy has zero Targets across companies/devices/groups, 'company' when it
  // has 1+. See deviceMatchesPolicy in worker/src/lib/alerts.ts.
  scope:       'global' | 'company';
  companyId:   string | null; // vestigial — superseded by companyIds below
  enabled:     boolean;
  targetOs:    string; // JSON array
  targetClass: string; // JSON array
  createdAt:   number;
  updatedAt:   number;
  monitors:    PolicyMonitor[];
  // Targets (migration 0032) — a heterogeneous OR-list: a device matches if
  // it satisfies ANY of companyIds/deviceIds/groupIds, not all. Populated by
  // the list endpoint; may be absent elsewhere.
  companyIds?:    string[];
  deviceIds?:  string[];
  groupIds?:   string[];
}

export interface PolicyCompanyTarget {
  companyId: string;
  name:     string;
}

export interface PolicyDeviceTarget {
  deviceId:   string;
  hostname:   string | null;
  companyName: string;
}

// Maintenance Policy (v1: 'one_time'/'weekly' recurrence only — see
// worker/src/lib/maintenance.ts). Targeting is Companies/Devices/Groups only,
// no OS/Class filter (matches Datto's real Maintenance Policy scope,
// narrower than Monitoring Policy above).
export type MaintenanceRecurrenceType = 'one_time' | 'weekly';

export interface MaintenancePolicy {
  id:                     string;
  name:                   string;
  description:            string | null;
  enabled:                boolean;
  recurrenceType:         MaintenanceRecurrenceType;
  oneTimeStartAt:         number | null;
  oneTimeDurationMinutes: number | null;
  weeklyDays:             string | null; // JSON int[], 0=Sun..6=Sat
  weeklyStartMinute:      number | null;
  weeklyDurationMinutes:  number | null;
  createdAt:              number;
  updatedAt:              number;
  companyIds?:   string[];
  deviceIds?: string[];
  groupIds?:  string[];
}

export interface MaintenanceRecurrenceBody {
  type: MaintenanceRecurrenceType;
  one_time_start_at?:         number;
  one_time_duration_minutes?: number;
  weekly_days?:               number[];
  weekly_start_minute?:       number;
  weekly_duration_minutes?:   number;
}

// Patch Policy — Windows Update Classification-based auto-approval plus a
// recurring scheduled install window, dispatched actively by the 2-minute
// cron (unlike Maintenance Policy's passive suppression-gate model). Same
// recurrence shape as MaintenancePolicy, duplicated not shared — see
// worker/src/lib/patchPolicies.ts.
// Trimmed to these two -- Critical Updates/Feature Packs/Service Packs/
// Tools/plain "Updates" are all effectively obsolete on modern Windows
// (Microsoft stopped populating Critical Updates in 10 1903, consolidating
// into Security Updates instead), so keeping them was noise, not
// future-proofing. See worker/src/lib/patchPolicies.ts's own comment.
export const AUTO_APPROVE_CLASSIFICATIONS = [
  'Security Updates', 'Update Rollups',
] as const;

export interface PatchPolicy {
  id:                     string;
  name:                   string;
  description:            string | null;
  enabled:                boolean;
  recurrenceType:         MaintenanceRecurrenceType;
  oneTimeStartAt:         number | null;
  oneTimeDurationMinutes: number | null;
  weeklyDays:             string | null; // JSON int[], 0=Sun..6=Sat
  weeklyStartMinute:      number | null;
  weeklyDurationMinutes:  number | null;
  autoApproveClassifications: string; // JSON array — Windows Update Classification names; [] = no auto-approval rule
  targetClass:            string; // JSON array — 'server'|'workstation'|'laptop', no OS dimension (Windows-only feature)
  autoReboot:             boolean;
  manageWindowsUpdate:    boolean;
  // Visibility + manual-approval only -- never auto-approved (see
  // autoApproveClassifications, which never includes drivers).
  includeDrivers:         boolean;
  // Independent of manageWindowsUpdate -- registers/unregisters the
  // separate Microsoft Update service (Office & other MS products).
  manageMicrosoftUpdate:  boolean;
  lastDispatchedAt:       number | null;
  createdAt:              number;
  updatedAt:              number;
  companyIds?:   string[];
  deviceIds?: string[];
  groupIds?:  string[];
}

// Host-wide singleton settings (currently just the Maintenance-Policy
// scheduling timezone) — see worker/src/db/schema.ts's hostSettings.
export interface HostSettings {
  id:        number;
  timezone:  string;
  updatedAt: number;
}

// Global RustDesk relay/rendezvous server config -- all fields null when
// unconfigured, meaning devices use RustDesk's own public servers.
export interface RustDeskSettings {
  idServer: string | null;
  relayServer: string | null;
  key: string | null;
  installer: { version: string | null; sizeBytes: number | null; uploadedAt: number | null } | null;
}

// Returned by GET /v1/admin/devices/:id/effective-monitors — a monitor that
// currently applies to this device, with its parent policy embedded (no
// `monitors` field on that embedded policy, unlike the full Policy type).
export interface EffectiveMonitor extends PolicyMonitor {
  policy: Omit<Policy, 'monitors'>;
}

export interface AlertState {
  id:                   string;
  is_alerting:          number; // SQLite boolean: 0 or 1
  condition_first_seen: number | null;
  alerted_at:           number | null;
  resolved_at:          number | null;
  updated_at:           number;
  // Rate limiting / circuit breaker (issue #169) -- notifications_muted_until
  // set and in the future means webhook/email for this alert are paused
  // (the alert itself is still tracked normally, this only mutes the
  // notification channel) until that timestamp.
  transition_window_started_at: number | null;
  transition_count:             number;
  notifications_muted_until:    number | null;
  device_id:            string;
  hostname:             string | null;
  os_type:              string | null;
  detected_class:       string | null;
  override_class:       string | null;
  company_id:            string;
  company_name:          string;
  monitor_id:           string;
  check_type:           CheckType;
  config:               string; // JSON
  priority:             AlertPriority;
  policy_id:            string;
  policy_name:          string;
  policy_scope:         string;
}

// ── Audit types ─────────────────────────────────────────────

export interface CPUInfo    { model: string; cores: number; speed_mhz: number }
export interface RAMInfo    { total_bytes: number; installed_bytes?: number }
export interface DiskInfo   { device: string; label: string; fs_type: string; total_bytes: number; free_bytes: number }
export interface NetworkInfo { name: string; hardware_addr: string; addrs: string[] }
export interface BIOSInfo   { vendor: string; version: string; release_date: string; serial_number?: string }
export interface SystemInfo { manufacturer?: string; model?: string; motherboard_vendor?: string; motherboard_model?: string }
export interface HardwareInfo {
  cpu: CPUInfo[]
  ram: RAMInfo
  disks: DiskInfo[]
  network: NetworkInfo[]
  bios?: BIOSInfo
  last_logged_in_user?: string
  architecture?: string
  system?: SystemInfo
  display_adapters?: string[]
  domain?: string
  windows_display_version?: string
  windows_installation_type?: string
  // Detected virtualization platform (e.g. "WSL2", "Hyper-V", "VMware") —
  // empty on bare metal or when undetectable.
  virtualization?: string
}
export interface SoftwareItem {
  name: string; version: string; publisher: string; installed_at: string;
  // Windows-only, both empty on Linux/macOS/an old pre-upgrade agent build.
  // See DeviceDetailPage.vue's softwareUninstallEligible() for how these
  // decide whether the Uninstall button even appears -- the worker
  // independently re-derives the same eligibility at dispatch time, this is
  // just for not showing a button that would only ever get rejected.
  uninstall_string?: string;
  quiet_uninstall_string?: string;
}
export interface ServiceItem  { name: string; display_name: string; status: string; start_type: string }
export interface AVEntry      { name: string; enabled: boolean; up_to_date: boolean }
export interface SecurityInfo { antivirus: AVEntry[]; firewall_enabled: boolean }
// Pending/missing Windows Update patch (Windows-only, scan+report only —
// see agent/internal/audit/patches.go and worker/src/routes/audit.ts).
// update_id is WUA's own stable identity GUID -- the key for fleet-wide
// approval decisions (see FleetPatch below); empty on pre-upgrade agents.
export interface PatchItem {
  update_id?: string
  title: string
  kb_article_ids: string[]
  severity: string // Critical | Important | Moderate | Low | Unspecified
  categories: string[]
  size_bytes?: number
  is_downloaded: boolean
  type: string // 'software'|'driver'
}

// A distinct Windows Update currently pending somewhere in the fleet, merged
// with its fleet-wide approval decision (see worker/src/routes/admin/patches.ts).
export interface FleetPatch {
  updateId: string
  title: string
  kbArticleIds: string[]
  severity: string
  categories: string[]
  type: string // 'software'|'driver'
  deviceIds: string[]
  status: 'pending' | 'approved' | 'ignored'
}

export interface DeviceAudit {
  id: string
  deviceId: string
  companyId: string
  auditType: string
  agentVersion: string | null
  createdAt: number
  hardware: HardwareInfo | null
  software: SoftwareItem[] | null
  services: ServiceItem[] | null
  security: SecurityInfo | null
  patches: PatchItem[] | null
}

export interface AuditChange {
  id: string
  deviceId: string
  companyId: string
  auditId: string
  category: string
  changeType: string
  itemName: string
  field: string | null
  oldValue: string | null
  newValue: string | null
  detectedAt: number
}

// ── Auth types ───────────────────────────────────────────────

export type Role = 'admin' | 'technician' | 'readonly';

export interface CurrentUser {
  id: string;
  email: string;
  displayName: string | null;
  role: Role;
  source?: 'break-glass' | 'session';
  authSource?: 'local' | 'microsoft';
}

export interface AppUser {
  id: string;
  email: string;
  displayName: string | null;
  role: Role;
  authSource: 'local' | 'microsoft';
  status: 'active' | 'disabled';
  createdAt: number;
  updatedAt: number;
  lastLoginAt: number | null;
  createdBy: string | null;
  receivesAlerts: boolean;
}

export interface WebhookEndpoint { id: string; url: string; enabled: boolean; createdAt: number; }
export interface NotificationEmail { id: string; email: string; enabled: boolean; createdAt: number; }
export type EmailProviderType = 'ses' | 'resend' | 'mailgun';
export interface EmailSettings {
  id: number;
  provider: EmailProviderType | null;
  fromAddress: string | null;
  enabled: boolean;
  hasConfig: boolean;
  updatedAt: number;
}

export interface SsoProvider {
  id: string;
  type: 'microsoft';
  name: string;
  directoryId: string;
  clientId: string;
  enabled: boolean;
  hasSecret: boolean;
  createdAt: number;
  updatedAt: number;
}

export interface SsoGroupRoleMapping {
  id: string;
  ssoProviderId: string;
  groupId: string;
  groupName: string | null;
  role: Role;
  createdAt: number;
}

export interface CustomField {
  id: string;
  name: string;
  key: string;
  sortOrder: number;
  createdAt: number;
}

export interface DeviceGroup {
  id: string;
  name: string;
  description: string | null;
  memberCount: number;
  deviceIds: string[];
  createdAt: number;
  updatedAt: number;
}

export interface DeviceGroupMember {
  deviceId: string;
  hostname: string | null;
  companyName: string;
}

export interface BrandingIdentity { productName: string; logoKey: string | null; supportUrl: string | null; }
export interface BrandingRevision { id: string; revision: number; publishedAt: number; }
export interface BrandingTheme {
  id: string;
  name: string;
  source: 'built_in' | 'custom';
  draftTokens: ThemeTokens | null;
  revisions: BrandingRevision[];
  active: boolean;
}

export interface PolicyGroupTarget {
  groupId: string;
  name: string;
}

export interface DeviceCustomFieldValue {
  id: string;
  name: string;
  sortOrder: number;
  value: string | null;
}

export interface Device {
  id: string;
  companyId: string;
  companyName: string | null;
  status: DeviceStatus;
  hostname: string | null;
  osType: string | null;
  osVersion: string | null;
  detectedClass: string | null;
  overrideClass: string | null;
  agentVersion: string | null;
  lastSeen: number | null;
  inventory: string | null;
  createdAt: number;
  approvedAt: number | null;
  warrantyExpiresAt: number | null;
  externalIp: string | null;
  maintenanceEndsAt: number | null;
  maintenanceReason: string | null;
  windowsUpdateManaged: boolean | null;
  windowsUpdateManagedAt: number | null;
  microsoftUpdateManaged: boolean | null;
  microsoftUpdateManagedAt: number | null;
  // Null = never evaluated (non-Windows, or not yet audited). Drives Patch
  // Policy's automatic exclusion of Hyper-V hosts from a Server-class/
  // company-wide sweep — see CLAUDE.md's Patch Management section. Only
  // actually excluded when combined with windowsInstallationType below —
  // a Client-OS desktop with Hyper-V enabled locally isn't a production
  // hypervisor host.
  isHyperVHost: boolean | null;
  // "Client" / "Server" / "Server Core" / ... — null = never evaluated.
  windowsInstallationType: string | null;
  // null = inherit companies.remoteAccessConsentRequired; true/false = an
  // explicit per-device override. See CLAUDE.md's Web Remote section
  // (issue #86).
  remoteAccessConsentOverride: boolean | null;
  // Fleet-visible pending-reboot state — see CLAUDE.md's Patch Management
  // section ("Reboot Required" / issue #89).
  pendingRebootRequired: boolean;
  pendingRebootDetectedAt: number | null;
  // Only on GET /devices/:id. Whether the agent currently holds an instant-push
  // (DeviceHub) socket; null = unknown / not available on this Worker.
  hubConnected?: boolean | null;
  // Populated once an install_rustdesk command has captured this device's
  // RustDesk connection id. Not secret -- the unattended password is
  // fetched separately and on-demand via api.devices.rustdeskPassword.
  rustdeskId: string | null;
}

// ── API client ───────────────────────────────────────────────

export type FeatureKey = 'discovery' | 'application_components' | 'webhooks' | 'os_update_management' | 'agent_monitors';
// forced = the host manages these (FEATURES_ALL); the dashboard shows them as always on.
export interface FeatureSettings { features: Record<FeatureKey, boolean>; forced: boolean; }

export const api = {
  saveToken(t: string)  { sessionStorage.removeItem('beacon_emergency_token'); localStorage.setItem('beacon_token', t); },
  saveEmergencyToken(t: string) { localStorage.removeItem('beacon_token'); sessionStorage.setItem('beacon_emergency_token', t); },
  clearToken()          { localStorage.removeItem('beacon_token'); sessionStorage.removeItem('beacon_emergency_token'); },
  hasToken(): boolean   { return !!token(); },

  auth: {
    login: (email: string, password: string) =>
      request<{ token: string; user: CurrentUser }>('POST', '/v1/auth/login', { email, password }, { skipAuthRedirect: true }),
    logout: () =>
      request<{ ok: boolean }>('POST', '/v1/auth/logout', undefined, { skipAuthRedirect: true }),
    me: () =>
      request<CurrentUser>('GET', '/v1/auth/me'),
    microsoftAvailable: () => request<{ available: boolean }>('GET', '/v1/auth/microsoft/available', undefined, { skipAuthRedirect: true }),
    microsoftLoginUrl: () => `${baseUrl}/v1/auth/microsoft/login`,
    microsoftExchange: (code: string) =>
      request<{ token: string; user: CurrentUser }>('POST', '/v1/auth/microsoft/exchange', { code }, { skipAuthRedirect: true }),
    verifyEmergencyAccess: async (secret: string) => {
      const res = await fetch(`${baseUrl}/v1/auth/me`, { headers: { Authorization: `Bearer ${secret}` } });
      if (!res.ok) throw new Error('unauthorized');
      return res.json() as Promise<CurrentUser>;
    },
  },

  users: {
    list:   () => request<AppUser[]>('GET', '/v1/admin/users'),
    create: (body: { email: string; displayName?: string; role: Role; password: string }) =>
      request<{ id: string }>('POST', '/v1/admin/users', body),
    update: (id: string, body: Partial<{ displayName: string; role: Role; status: 'active' | 'disabled'; receivesAlerts: boolean }>) =>
      request<{ ok: boolean }>('PATCH', `/v1/admin/users/${id}`, body),
    resetPassword: (id: string, password: string) =>
      request<{ ok: boolean }>('POST', `/v1/admin/users/${id}/reset-password`, { password }),
    delete: (id: string) => request<{ ok: boolean }>('DELETE', `/v1/admin/users/${id}`),
  },

  webhooks: {
    list:   () => request<WebhookEndpoint[]>('GET', '/v1/admin/webhooks'),
    create: (url: string) => request<{ id: string }>('POST', '/v1/admin/webhooks', { url }),
    update: (id: string, body: Partial<{ enabled: boolean; url: string }>) =>
      request<{ ok: boolean }>('PATCH', `/v1/admin/webhooks/${id}`, body),
    delete: (id: string) => request<{ ok: boolean }>('DELETE', `/v1/admin/webhooks/${id}`),
  },

  notificationEmails: {
    list:   () => request<NotificationEmail[]>('GET', '/v1/admin/notification-emails'),
    create: (email: string) => request<{ id: string }>('POST', '/v1/admin/notification-emails', { email }),
    update: (id: string, body: Partial<{ enabled: boolean; email: string }>) =>
      request<{ ok: boolean }>('PATCH', `/v1/admin/notification-emails/${id}`, body),
    delete: (id: string) => request<{ ok: boolean }>('DELETE', `/v1/admin/notification-emails/${id}`),
  },

  emailSettings: {
    get: () => request<EmailSettings>('GET', '/v1/admin/email-settings'),
    update: (body: { provider?: EmailProviderType; fromAddress?: string; enabled?: boolean; config?: Record<string, string> }) =>
      request<{ ok: boolean }>('PATCH', '/v1/admin/email-settings', body),
    test: () => request<{ ok: boolean; error?: string }>('POST', '/v1/admin/email-settings/test'),
  },

  customFields: {
    list:   () => request<CustomField[]>('GET', '/v1/admin/custom-fields'),
    create: (name: string, key?: string) => request<{ id: string }>('POST', '/v1/admin/custom-fields', { name, key }),
    update: (id: string, body: Partial<{ name: string; sort_order: number; key: string }>) =>
      request<{ ok: boolean }>('PATCH', `/v1/admin/custom-fields/${id}`, body),
    delete: (id: string) => request<{ ok: boolean }>('DELETE', `/v1/admin/custom-fields/${id}`),
  },

  branding: {
    list: () => request<BrandingTheme[]>('GET', '/v1/branding/admin/themes'),
    create: (name: string, tokens: ThemeTokens) => request<{ id: string }>('POST', '/v1/branding/admin/themes', { name, tokens }),
    update: (id: string, body: Partial<{ name: string; tokens: ThemeTokens }>) =>
      request<{ ok: boolean }>('PATCH', `/v1/branding/admin/themes/${id}`, body),
    publish: (id: string) => request<BrandingRevision>('POST', `/v1/branding/admin/themes/${id}/publish`),
    activateBuiltIn: (id: string) => request<{ ok: boolean }>('POST', `/v1/branding/admin/themes/${id}/activate`),
    activate: (revisionId: string) => request<{ ok: boolean }>('POST', `/v1/branding/admin/revisions/${revisionId}/activate`),
    delete: (id: string) => request<{ ok: boolean }>('DELETE', `/v1/branding/admin/themes/${id}`),
    identity: {
      get: () => request<BrandingIdentity>('GET', '/v1/branding/identity'),
      update: (body: { productName: string; supportUrl?: string | null }) => request<{ ok: boolean }>('PATCH', '/v1/branding/admin/identity', body),
    },
    logo: {
      upload: (file: File) => uploadFile<{ logoKey: string }>('/v1/branding/admin/logo', file),
      remove: () => request<{ ok: boolean }>('DELETE', '/v1/branding/admin/logo'),
    },
  },

  groups: {
    list:   () => request<DeviceGroup[]>('GET', '/v1/admin/groups'),
    get:    (id: string) => request<DeviceGroup>('GET', `/v1/admin/groups/${id}`),
    create: (body: { name: string; description?: string }) => request<{ id: string }>('POST', '/v1/admin/groups', body),
    update: (id: string, body: Partial<{ name: string; description: string }>) =>
      request<{ ok: boolean }>('PATCH', `/v1/admin/groups/${id}`, body),
    delete: (id: string) => request<{ ok: boolean }>('DELETE', `/v1/admin/groups/${id}`),
    members: {
      list:    (groupId: string) => request<DeviceGroupMember[]>('GET', `/v1/admin/groups/${groupId}/members`),
      add:     (groupId: string, deviceId: string) =>
        request<{ ok: boolean }>('POST', `/v1/admin/groups/${groupId}/members`, { device_id: deviceId }),
      addBulk: (groupId: string, deviceIds: string[]) =>
        request<{ ok: boolean; added: number }>('POST', `/v1/admin/groups/${groupId}/members/bulk`, { device_ids: deviceIds }),
      remove:  (groupId: string, deviceId: string) =>
        request<{ ok: boolean }>('DELETE', `/v1/admin/groups/${groupId}/members/${deviceId}`),
    },
  },

  sso: {
    providers: {
      list:   () => request<SsoProvider[]>('GET', '/v1/admin/sso/providers'),
      create: (body: { name: string; directoryId: string; clientId: string; clientSecret: string }) =>
        request<{ id: string }>('POST', '/v1/admin/sso/providers', body),
      update: (id: string, body: Partial<{ name: string; directoryId: string; clientId: string; clientSecret: string; enabled: boolean }>) =>
        request<{ ok: boolean }>('PATCH', `/v1/admin/sso/providers/${id}`, body),
      delete: (id: string) => request<{ ok: boolean }>('DELETE', `/v1/admin/sso/providers/${id}`),
      searchGroups: (id: string, search: string) =>
        request<{ id: string; displayName?: string }[]>('GET', `/v1/admin/sso/providers/${id}/groups?search=${encodeURIComponent(search)}`),
    },
    groupMappings: {
      list:   (providerId: string) => request<SsoGroupRoleMapping[]>('GET', `/v1/admin/sso/providers/${providerId}/group-mappings`),
      create: (providerId: string, body: { groupId: string; groupName?: string; role: Role }) =>
        request<{ id: string }>('POST', `/v1/admin/sso/providers/${providerId}/group-mappings`, body),
      delete: (providerId: string, mappingId: string) =>
        request<{ ok: boolean }>('DELETE', `/v1/admin/sso/providers/${providerId}/group-mappings/${mappingId}`),
    },
  },

  summary: {
    get: () => request<Summary>('GET', '/v1/admin/summary'),
  },

  dashboards: {
    list: () => request<Dashboard[]>('GET', '/v1/admin/dashboards'),
    get: (id: string) => request<DashboardDetail>('GET', `/v1/admin/dashboards/${id}`),
    data: (id: string, companyId?: string) => request<DashboardData>('GET', `/v1/admin/dashboards/${id}/data${companyId ? `?company_id=${encodeURIComponent(companyId)}` : ''}`),
    create: (body: { name: string; template: 'default' | 'blank' }) => request<DashboardDetail>('POST', '/v1/admin/dashboards', body),
    update: (id: string, body: Partial<{ name: string; sortOrder: number; isHome: boolean; companyIds: string[] }>) => request<DashboardDetail>('PATCH', `/v1/admin/dashboards/${id}`, body),
    clone: (id: string, body?: { name?: string }) => request<DashboardDetail>('POST', `/v1/admin/dashboards/${id}/clone`, body ?? {}),
    delete: (id: string) => request<{ ok: boolean }>('DELETE', `/v1/admin/dashboards/${id}`),
    widgets: {
      create: (dashboardId: string, body: { type: DashboardWidgetType; title?: string; layout?: { x: number; y: number; w: number; h: number } }) => request<DashboardWidget>('POST', `/v1/admin/dashboards/${dashboardId}/widgets`, body),
      update: (dashboardId: string, widgetId: string, body: { title?: string | null; layout?: { x: number; y: number; w: number; h: number }; config?: Record<string, unknown> }) => request<{ ok: boolean }>('PATCH', `/v1/admin/dashboards/${dashboardId}/widgets/${widgetId}`, body),
      delete: (dashboardId: string, widgetId: string) => request<{ ok: boolean }>('DELETE', `/v1/admin/dashboards/${dashboardId}/widgets/${widgetId}`),
    },
  },

  components: {
    list:   (companyId?: string)  => request<Component[]>('GET', `/v1/admin/components${companyId ? `?company_id=${encodeURIComponent(companyId)}` : ''}`),
    get:    (id: string)          => request<Component>('GET', `/v1/admin/components/${id}`),
    create: (body: {
      name: string;
      description?: string | null;
      category?: string | null;
      type?: 'script' | 'application';
      scope?: 'global' | 'company';
      shell?: string;
      script?: string;
      timeout_seconds?: number;
      post_conditions?: PostCondition[];
      target_os?: string | null;
      requires_admin?: boolean;
    })                            => request<Component>('POST', '/v1/admin/components', body),
    update: (id: string, body: Partial<{
      name: string;
      description: string | null;
      category: string | null;
      type: 'script' | 'application';
      scope: 'global' | 'company';
      shell: string;
      script: string;
      timeout_seconds: number;
      post_conditions: PostCondition[];
      target_os: string | null;
      requires_admin: boolean;
    }>)                           => request<{ ok: boolean }>('PATCH', `/v1/admin/components/${id}`, body),
    delete: (id: string)          => request<{ ok: boolean }>('DELETE', `/v1/admin/components/${id}`),
    clone:  (id: string, name?: string) => request<Component>('POST', `/v1/admin/components/${id}/clone`, { name }),
    store: {
      list: () => request<Component[]>('GET', '/v1/admin/components/store'),
    },
    companies: {
      list:   (componentId: string) => request<ComponentCompany[]>('GET', `/v1/admin/components/${componentId}/companies`),
      add:    (componentId: string, companyId: string) => request<{ ok: boolean }>('POST', `/v1/admin/components/${componentId}/companies`, { company_id: companyId }),
      remove: (componentId: string, companyId: string) => request<{ ok: boolean }>('DELETE', `/v1/admin/components/${componentId}/companies/${companyId}`),
    },
    variables: {
      list:   (componentId: string) => request<ComponentVariable[]>('GET', `/v1/admin/components/${componentId}/variables`),
      create: (componentId: string, body: {
        name: string;
        label: string;
        type?: ComponentVariableType;
        options?: ComponentVariableOption[];
        default_value?: string | null;
        description?: string | null;
        required?: boolean;
        sort_order?: number;
      }) => request<ComponentVariable>('POST', `/v1/admin/components/${componentId}/variables`, body),
      update: (componentId: string, variableId: string, body: Partial<{
        name: string;
        label: string;
        type: ComponentVariableType;
        options: ComponentVariableOption[];
        default_value: string | null;
        description: string | null;
        required: boolean;
        sort_order: number;
      }>) => request<{ ok: boolean }>('PATCH', `/v1/admin/components/${componentId}/variables/${variableId}`, body),
      delete: (componentId: string, variableId: string) =>
        request<{ ok: boolean }>('DELETE', `/v1/admin/components/${componentId}/variables/${variableId}`),
    },
    files: {
      upload: async (componentId: string, file: File, sha256: string): Promise<ComponentFile> => {
        const res = await fetch(`${baseUrl}/v1/admin/components/${componentId}/files`, {
          method: 'POST',
          headers: {
            'Authorization': `Bearer ${token()}`,
            'Content-Type': file.type || 'application/octet-stream',
            'X-File-Name': encodeURIComponent(file.name),
            'X-File-SHA256': sha256,
            'X-File-Architecture': 'amd64',
            'X-File-Size': String(file.size),
          },
          body: file,
        });
        if (!res.ok) throw new Error(`${res.status}: ${await res.text().catch(() => res.statusText)}`);
        return res.json();
      },
      remove: (componentId: string, fileId: string) =>
        request<{ ok: boolean }>('DELETE', `/v1/admin/components/${componentId}/files/${fileId}`),
    },
    application: {
      save: (componentId: string, body: {
        installer_file_id: string;
        installer_arguments?: string[];
        timeout_seconds?: number;
        detection_type?: 'none' | 'msi_product_code' | 'powershell';
        detection_value?: string | null;
      }) => request<ComponentApplication>('PUT', `/v1/admin/components/${componentId}/application`, body),
    },
  },

  jobs: {
    list:   (params?: { type?: string; status?: string }) => {
      const qs = new URLSearchParams(params as Record<string, string>).toString();
      return request<Job[]>('GET', `/v1/admin/jobs${qs ? `?${qs}` : ''}`);
    },
    get:    (id: string)          => request<JobDetail>('GET', `/v1/admin/jobs/${id}`),
    create: (body: {
      name: string;
      description?: string;
      type?: 'quick' | 'scheduled';
      components: ComponentRef[];
      target_type?: string;
      target_ids?: string[];
      scheduled_at?: number;
      expires_at?: number;
      run_as_system?: boolean;
    })                            => request<Job>('POST', '/v1/admin/jobs', body),
    cancel: (id: string)          => request<{ ok: boolean }>('DELETE', `/v1/admin/jobs/${id}`),
    purge:  (id: string)          => request<{ ok: boolean }>('DELETE', `/v1/admin/jobs/${id}/purge`),
  },

  companies: {
    list:   () => request<Company[]>('GET', '/v1/admin/companies'),
    create: (body: {
      name: string;
      auto_approve_default?: boolean;
      privacy_mode_default?: boolean;
      patch_management_excluded?: boolean;
      remote_access_consent_required?: boolean;
      rustdesk_enabled?: boolean;
      website?: string | null;
      notes?: string | null;
      contact_name?: string | null;
      contact_email?: string | null;
      contact_phone?: string | null;
    }) => request<Company>('POST', '/v1/admin/companies', body),
    update: (id: string, body: {
      name?: string;
      auto_approve_default?: boolean;
      privacy_mode_default?: boolean;
      patch_management_excluded?: boolean;
      remote_access_consent_required?: boolean;
      rustdesk_enabled?: boolean;
      status?: 'active' | 'suspended';
      website?: string | null;
      notes?: string | null;
    }) => request<{ ok: boolean }>('PATCH', `/v1/admin/companies/${id}`, body),

    contacts: {
      list: (companyId: string) =>
        request<CompanyContact[]>('GET', `/v1/admin/companies/${companyId}/contacts`),
      create: (companyId: string, body: { name: string; title?: string | null; email?: string | null; phone?: string | null; is_primary?: boolean }) =>
        request<CompanyContact>('POST', `/v1/admin/companies/${companyId}/contacts`, body),
      update: (companyId: string, contactId: string, body: { name?: string; title?: string | null; email?: string | null; phone?: string | null; is_primary?: boolean }) =>
        request<{ ok: boolean }>('PATCH', `/v1/admin/companies/${companyId}/contacts/${contactId}`, body),
      delete: (companyId: string, contactId: string) =>
        request<{ ok: boolean }>('DELETE', `/v1/admin/companies/${companyId}/contacts/${contactId}`),
    },

    locations: {
      list: (companyId: string) =>
        request<CompanyLocation[]>('GET', `/v1/admin/companies/${companyId}/locations`),
      create: (companyId: string, body: { name: string; is_primary?: boolean; street?: string | null; city?: string | null; state?: string | null; zip?: string | null; country?: string | null }) =>
        request<CompanyLocation>('POST', `/v1/admin/companies/${companyId}/locations`, body),
      update: (companyId: string, locationId: string, body: { name?: string; is_primary?: boolean; street?: string | null; city?: string | null; state?: string | null; zip?: string | null; country?: string | null }) =>
        request<{ ok: boolean }>('PATCH', `/v1/admin/companies/${companyId}/locations/${locationId}`, body),
      delete: (companyId: string, locationId: string) =>
        request<{ ok: boolean }>('DELETE', `/v1/admin/companies/${companyId}/locations/${locationId}`),
    },

    variables: {
      list: (companyId: string) =>
        request<CompanyVariable[]>('GET', `/v1/admin/companies/${companyId}/variables`),
      create: (companyId: string, body: { key: string; is_secret?: boolean; value?: string | null; description?: string | null }) =>
        request<CompanyVariable>('POST', `/v1/admin/companies/${companyId}/variables`, body),
      update: (companyId: string, varId: string, body: { value?: string | null; description?: string | null }) =>
        request<CompanyVariable>('PATCH', `/v1/admin/companies/${companyId}/variables/${varId}`, body),
      delete: (companyId: string, varId: string) =>
        request<{ ok: boolean }>('DELETE', `/v1/admin/companies/${companyId}/variables/${varId}`),
    },

    discovery: {
      get: (companyId: string) =>
        request<NetworkDiscoveryConfig | null>('GET', `/v1/admin/companies/${companyId}/discovery`),
      save: (companyId: string, body: { probe_device_id: string; cidr_ranges: string[]; scan_interval_minutes?: number; enabled?: boolean; snmp_enabled?: boolean; ssh_enabled?: boolean }) =>
        request<NetworkDiscoveryConfig>('POST', `/v1/admin/companies/${companyId}/discovery`, body),
      scanNow: (companyId: string) =>
        request<{ ok: boolean }>('POST', `/v1/admin/companies/${companyId}/discovery/scan-now`),
    },

    discoveredDevices: {
      list: (companyId: string) =>
        request<DiscoveredDevice[]>('GET', `/v1/admin/companies/${companyId}/discovered-devices`),
      update: (companyId: string, deviceId: string, body: { dismissed: boolean }) =>
        request<{ ok: boolean }>('PATCH', `/v1/admin/companies/${companyId}/discovered-devices/${deviceId}`, body),
      delete: (companyId: string, deviceId: string) =>
        request<{ ok: boolean }>('DELETE', `/v1/admin/companies/${companyId}/discovered-devices/${deviceId}`),
    },

    tokens: {
      list: (companyId: string) =>
        request<EnrollmentToken[]>('GET', `/v1/admin/companies/${companyId}/tokens`),
      create: (companyId: string, body: { auto_approve?: boolean | null; max_uses?: number | null; expires_in_days?: number | null }) =>
        request<{ id: string; raw_token: string; expires_at: number | null; max_uses: number | null }>(
          'POST', `/v1/admin/companies/${companyId}/tokens`, body),
      revoke: (companyId: string, tokenId: string) =>
        request<{ ok: boolean }>('DELETE', `/v1/admin/companies/${companyId}/tokens/${tokenId}`),
      delete: (companyId: string, tokenId: string) =>
        request<{ ok: boolean }>('DELETE', `/v1/admin/companies/${companyId}/tokens/${tokenId}/permanent`),
    },
  },

  policies: {
    list: (params?: { scope?: 'global' | 'company' }) => {
      const qs = params ? new URLSearchParams(params as Record<string, string>).toString() : '';
      return request<Policy[]>('GET', `/v1/admin/policies${qs ? `?${qs}` : ''}`);
    },
    create: (body: {
      name:          string;
      description?:  string | null;
      target_os?:    string[];
      target_class?: string[];
      clone_from?:   string;
    }) => request<Policy>('POST', '/v1/admin/policies', body),
    update: (id: string, body: {
      name?:         string;
      description?:  string | null;
      enabled?:      boolean;
      target_os?:    string[];
      target_class?: string[];
    }) => request<{ ok: boolean }>('PATCH', `/v1/admin/policies/${id}`, body),
    delete: (id: string) => request<{ ok: boolean }>('DELETE', `/v1/admin/policies/${id}`),
    monitors: {
      list: (policyId: string) =>
        request<PolicyMonitor[]>('GET', `/v1/admin/policies/${policyId}/monitors`),
      create: (policyId: string, body: {
        check_type:                CheckType;
        config:                    Record<string, unknown>;
        alert_priority?:           AlertPriority;
        sustained_minutes?:        number;
        check_interval_minutes?:  number;
        auto_resolve?:             boolean;
        auto_resolve_after_minutes?: number;
        notify_webhook?:           boolean;
        notify_email?:             boolean;
      }) => request<{ monitor_id: string }>('POST', `/v1/admin/policies/${policyId}/monitors`, body),
      update: (policyId: string, mid: string, body: {
        enabled?:                boolean;
        config?:                 Record<string, unknown>;
        alert_priority?:         AlertPriority;
        sustained_minutes?:      number;
        check_interval_minutes?: number;
        auto_resolve?:           boolean;
        auto_resolve_after_minutes?: number;
        notify_webhook?:         boolean;
        notify_email?:           boolean;
      }) => request<{ ok: boolean }>('PATCH', `/v1/admin/policies/${policyId}/monitors/${mid}`, body),
      delete: (policyId: string, mid: string) =>
        request<{ ok: boolean }>('DELETE', `/v1/admin/policies/${policyId}/monitors/${mid}`),
    },
    groups: {
      list: (policyId: string) => request<PolicyGroupTarget[]>('GET', `/v1/admin/policies/${policyId}/groups`),
      add:  (policyId: string, groupId: string) =>
        request<{ ok: boolean }>('POST', `/v1/admin/policies/${policyId}/groups`, { group_id: groupId }),
      remove: (policyId: string, groupId: string) =>
        request<{ ok: boolean }>('DELETE', `/v1/admin/policies/${policyId}/groups/${groupId}`),
    },
    companies: {
      list: (policyId: string) => request<PolicyCompanyTarget[]>('GET', `/v1/admin/policies/${policyId}/companies`),
      add:  (policyId: string, companyId: string) =>
        request<{ ok: boolean }>('POST', `/v1/admin/policies/${policyId}/companies`, { company_id: companyId }),
      remove: (policyId: string, companyId: string) =>
        request<{ ok: boolean }>('DELETE', `/v1/admin/policies/${policyId}/companies/${companyId}`),
    },
    devices: {
      list: (policyId: string) => request<PolicyDeviceTarget[]>('GET', `/v1/admin/policies/${policyId}/devices`),
      add:  (policyId: string, deviceId: string) =>
        request<{ ok: boolean }>('POST', `/v1/admin/policies/${policyId}/devices`, { device_id: deviceId }),
      remove: (policyId: string, deviceId: string) =>
        request<{ ok: boolean }>('DELETE', `/v1/admin/policies/${policyId}/devices/${deviceId}`),
    },
  },

  maintenancePolicies: {
    list: () => request<MaintenancePolicy[]>('GET', '/v1/admin/maintenance-policies'),
    create: (body: {
      name:         string;
      description?: string | null;
      enabled?:     boolean;
      recurrence?:  MaintenanceRecurrenceBody;
      clone_from?:  string;
    }) => request<MaintenancePolicy>('POST', '/v1/admin/maintenance-policies', body),
    update: (id: string, body: {
      name?:        string;
      description?: string | null;
      enabled?:     boolean;
      recurrence?:  MaintenanceRecurrenceBody;
    }) => request<{ ok: boolean }>('PATCH', `/v1/admin/maintenance-policies/${id}`, body),
    delete: (id: string) => request<{ ok: boolean }>('DELETE', `/v1/admin/maintenance-policies/${id}`),
    companies: {
      list: (policyId: string) => request<PolicyCompanyTarget[]>('GET', `/v1/admin/maintenance-policies/${policyId}/companies`),
      add:  (policyId: string, companyId: string) =>
        request<{ ok: boolean }>('POST', `/v1/admin/maintenance-policies/${policyId}/companies`, { company_id: companyId }),
      remove: (policyId: string, companyId: string) =>
        request<{ ok: boolean }>('DELETE', `/v1/admin/maintenance-policies/${policyId}/companies/${companyId}`),
    },
    devices: {
      list: (policyId: string) => request<PolicyDeviceTarget[]>('GET', `/v1/admin/maintenance-policies/${policyId}/devices`),
      add:  (policyId: string, deviceId: string) =>
        request<{ ok: boolean }>('POST', `/v1/admin/maintenance-policies/${policyId}/devices`, { device_id: deviceId }),
      remove: (policyId: string, deviceId: string) =>
        request<{ ok: boolean }>('DELETE', `/v1/admin/maintenance-policies/${policyId}/devices/${deviceId}`),
    },
    groups: {
      list: (policyId: string) => request<PolicyGroupTarget[]>('GET', `/v1/admin/maintenance-policies/${policyId}/groups`),
      add:  (policyId: string, groupId: string) =>
        request<{ ok: boolean }>('POST', `/v1/admin/maintenance-policies/${policyId}/groups`, { group_id: groupId }),
      remove: (policyId: string, groupId: string) =>
        request<{ ok: boolean }>('DELETE', `/v1/admin/maintenance-policies/${policyId}/groups/${groupId}`),
    },
  },

  patchPolicies: {
    list: () => request<PatchPolicy[]>('GET', '/v1/admin/patch-policies'),
    create: (body: {
      name:          string;
      description?:  string | null;
      enabled?:      boolean;
      recurrence?:   MaintenanceRecurrenceBody;
      auto_approve_classifications?: string[];
      target_class?: string[];
      auto_reboot?:  boolean;
      manage_windows_update?: boolean;
      include_drivers?: boolean;
      manage_microsoft_update?: boolean;
      clone_from?:   string;
    }) => request<PatchPolicy>('POST', '/v1/admin/patch-policies', body),
    update: (id: string, body: {
      name?:         string;
      description?:  string | null;
      enabled?:      boolean;
      recurrence?:   MaintenanceRecurrenceBody;
      auto_approve_classifications?: string[];
      target_class?: string[];
      auto_reboot?:  boolean;
      manage_windows_update?: boolean;
      include_drivers?: boolean;
      manage_microsoft_update?: boolean;
    }) => request<{ ok: boolean }>('PATCH', `/v1/admin/patch-policies/${id}`, body),
    delete: (id: string) => request<{ ok: boolean }>('DELETE', `/v1/admin/patch-policies/${id}`),
    companies: {
      list: (policyId: string) => request<PolicyCompanyTarget[]>('GET', `/v1/admin/patch-policies/${policyId}/companies`),
      add:  (policyId: string, companyId: string) =>
        request<{ ok: boolean }>('POST', `/v1/admin/patch-policies/${policyId}/companies`, { company_id: companyId }),
      remove: (policyId: string, companyId: string) =>
        request<{ ok: boolean }>('DELETE', `/v1/admin/patch-policies/${policyId}/companies/${companyId}`),
    },
    devices: {
      list: (policyId: string) => request<PolicyDeviceTarget[]>('GET', `/v1/admin/patch-policies/${policyId}/devices`),
      add:  (policyId: string, deviceId: string) =>
        request<{ ok: boolean }>('POST', `/v1/admin/patch-policies/${policyId}/devices`, { device_id: deviceId }),
      remove: (policyId: string, deviceId: string) =>
        request<{ ok: boolean }>('DELETE', `/v1/admin/patch-policies/${policyId}/devices/${deviceId}`),
    },
    groups: {
      list: (policyId: string) => request<PolicyGroupTarget[]>('GET', `/v1/admin/patch-policies/${policyId}/groups`),
      add:  (policyId: string, groupId: string) =>
        request<{ ok: boolean }>('POST', `/v1/admin/patch-policies/${policyId}/groups`, { group_id: groupId }),
      remove: (policyId: string, groupId: string) =>
        request<{ ok: boolean }>('DELETE', `/v1/admin/patch-policies/${policyId}/groups/${groupId}`),
    },
  },

  settings: {
    features: {
      get: () => request<FeatureSettings>('GET', '/v1/admin/settings/features'),
      update: (body: Partial<Record<FeatureKey, boolean>>) => request<FeatureSettings>('PATCH', '/v1/admin/settings/features', body),
    },
    get: () => request<HostSettings>('GET', '/v1/admin/settings'),
    update: (body: { timezone?: string }) => request<{ ok: boolean }>('PATCH', '/v1/admin/settings', body),
  },

  rustdeskSettings: {
    get: () => request<RustDeskSettings>('GET', '/v1/admin/rustdesk-settings'),
    update: (body: { id_server?: string | null; relay_server?: string | null; key?: string | null }) =>
      request<{ ok: boolean }>('PATCH', '/v1/admin/rustdesk-settings', body),
    uploadInstaller: async (file: File, version: string, sha256: string): Promise<{ ok: boolean }> => {
      const res = await fetch(`${baseUrl}/v1/admin/rustdesk-settings/admin/installer`, {
        method: 'POST',
        headers: {
          'Authorization': `Bearer ${token()}`,
          'Content-Type': 'application/octet-stream',
          'X-File-Version': version,
          'X-File-SHA256': sha256,
          'X-File-Size': String(file.size),
        },
        body: file,
      });
      if (!res.ok) throw new Error(`${res.status}: ${await res.text().catch(() => res.statusText)}`);
      return res.json();
    },
  },

  alerts: {
    list: (status: 'active' | 'all' = 'active', search = '', companyId = '', deviceId = '') =>
      request<AlertState[]>('GET', `/v1/admin/alerts?status=${status}${search ? `&search=${encodeURIComponent(search)}` : ''}${companyId ? `&company_id=${encodeURIComponent(companyId)}` : ''}${deviceId ? `&device_id=${encodeURIComponent(deviceId)}` : ''}`),
    get: (id: string) =>
      request<AlertState>('GET', `/v1/admin/alerts/${id}`),
    resolve: (id: string) =>
      request<{ ok: boolean }>('POST', `/v1/admin/alerts/${id}/resolve`),
  },

  activityLog: {
    list: (filters: ActivityLogFilters = {}) => {
      const params = new URLSearchParams();
      for (const [k, v] of Object.entries(filters)) {
        if (v !== undefined && v !== '') params.set(k, String(v));
      }
      const qs = params.toString();
      return request<{ rows: ActivityLogEntry[]; total: number }>('GET', `/v1/admin/activity-log${qs ? `?${qs}` : ''}`);
    },
  },

  patches: {
    list: () => request<{ patches: FleetPatch[]; needsRescan: number }>('GET', '/v1/admin/patches'),
    setStatus: (updateId: string, body: { status: 'approved' | 'ignored' | 'pending'; title?: string; kb_article_ids?: string[]; severity?: string }) =>
      request<{ ok: boolean }>('PATCH', `/v1/admin/patches/${encodeURIComponent(updateId)}`, body),
  },

  devices: {
    list:    (status?: DeviceStatus) => request<Device[]>('GET', `/v1/admin/devices${status ? `?status=${status}` : ''}`),
    get:     (id: string)            => request<Device>('GET', `/v1/admin/devices/${id}`),
    update:  (id: string, body: { warranty_expires_at?: number | null; remote_access_consent_override?: boolean | null }) =>
      request<{ ok: boolean }>('PATCH', `/v1/admin/devices/${id}`, body),
    approve: (id: string)            => request<{ ok: boolean }>('POST', `/v1/admin/devices/${id}/approve`),
    revoke:  (id: string)            => request<{ ok: boolean }>('POST', `/v1/admin/devices/${id}/revoke`),
    delete:  (id: string)            => request<{ ok: boolean }>('DELETE', `/v1/admin/devices/${id}`),
    effectiveMonitors: (id: string)  => request<EffectiveMonitor[]>('GET', `/v1/admin/devices/${id}/effective-monitors`),
    rustdeskPassword: (id: string)  => request<{ password: string }>('GET', `/v1/admin/devices/${id}/rustdesk-password`),
    commands: {
      list:   (deviceId: string) =>
        request<DeviceCommand[]>('GET', `/v1/admin/devices/${deviceId}/commands`),
      create: (deviceId: string, body: { type: 'run_script' | 'reboot' | 'run_audit' | 'restart_agent' | 'force_update' | 'install_patches' | 'uninstall_agent' | 'manage_software' | 'uninstall_software' | 'list_remote_sessions' | 'install_rustdesk'; shell?: string; script?: string; timeout_seconds?: number; update_ids?: string[]; package_ids?: string[]; software_name?: string }) =>
        request<{ id: string }>('POST', `/v1/admin/devices/${deviceId}/commands`, body),
    },
    maintenance: {
      set: (deviceId: string, body: { ends_at: number; reason?: string }) =>
        request<{ ok: boolean }>('POST', `/v1/admin/devices/${deviceId}/maintenance`, body),
      end: (deviceId: string) =>
        request<{ ok: boolean }>('DELETE', `/v1/admin/devices/${deviceId}/maintenance`),
    },
    audit: {
      latest:  (deviceId: string) =>
        request<DeviceAudit | null>('GET', `/v1/admin/devices/${deviceId}/audit/latest`),
      changes: (deviceId: string, limit = 100) =>
        request<AuditChange[]>('GET', `/v1/admin/devices/${deviceId}/audit/changes?limit=${limit}`),
    },
    customFields: {
      list: (deviceId: string) =>
        request<DeviceCustomFieldValue[]>('GET', `/v1/admin/devices/${deviceId}/custom-fields`),
      set: (deviceId: string, fieldId: string, value: string | null) =>
        request<{ ok: boolean }>('PATCH', `/v1/admin/devices/${deviceId}/custom-fields/${fieldId}`, { value }),
    },
  },
  sessions: {
    // elevated (screen_share only) needs no accompanying credentials --
    // the agent relaunches the helper with its own SYSTEM token, not an
    // Administrator token obtained from the logged-in user. targetSessionId
    // (screen_share only) picks a specific RDS/AVD session on a
    // Server-class device instead of the default console session -- see
    // DeviceDetailPage.vue's "Choose Session" picker. An options object,
    // not more positional params -- this was already gaining its second
    // real optional argument, past the point positional params stay
    // readable. See worker/src/routes/sessions.ts.
    open: (
      deviceId: string, companyId: string, sessionType: 'shell' | 'tcp_tunnel' | 'screen_share',
      opts?: { elevated?: boolean; targetSessionId?: number; monitor?: string },
    ) =>
      request<{ session_id: string; client_ws_url: string }>('POST', '/v1/sessions', {
        device_id: deviceId, company_id: companyId, session_type: sessionType,
        ...(opts?.elevated ? { elevated: true } : {}),
        ...(opts?.targetSessionId !== undefined ? { target_session_id: opts.targetSessionId } : {}),
        ...(opts?.monitor ? { monitor: opts.monitor } : {}),
      }),
    // Polled by WebRemotePage.vue's Displays switcher shortly after a
    // screen_share session opens -- the per-session helper reports its
    // enumerated monitors independently of the browser's own RFB
    // connection, see worker/src/routes/sessions.ts.
    displays: (sessionId: string) =>
      request<{ displays: SessionDisplay[] }>('GET', `/v1/sessions/${sessionId}/displays`),
    // Polled by WebRemotePage.vue while status is still "connecting" for a
    // screen_share session -- status is null until the end user has
    // answered (or if consent wasn't required for this session at all),
    // 'accepted'/'declined'/'timed_out' once beacon-screenshare.exe has
    // reported an outcome. See CLAUDE.md's Web Remote section (issue #86).
    consent: (sessionId: string) =>
      request<{ status: 'accepted' | 'declined' | 'timed_out' | null }>('GET', `/v1/sessions/${sessionId}/consent`),
    // Requests an in-place monitor switch on an already-open screen_share
    // session -- no reconnect, see worker/src/routes/sessions.ts's own
    // doc comment for why this replaced opening a whole new session.
    switchMonitor: (sessionId: string, monitor: string) =>
      request<{ ok: boolean }>('POST', `/v1/sessions/${sessionId}/switch-monitor`, { monitor }),
    // File transfer -- toolbar icon -> Upload/Download -> a file picker,
    // matching Datto RMM's own flow. fileRequests covers the two
    // directions with no file bytes of their own (a directory listing,
    // or requesting a specific remote file be fetched); files.upload/
    // download are the two calls that actually move bytes through the
    // worker. See worker/src/routes/sessions.ts's own "Web Remote file
    // transfer" section for the full request/result shapes.
    fileRequests: {
      create: (sessionId: string, type: 'browse' | 'download', path: string) =>
        request<{ id: string }>('POST', `/v1/sessions/${sessionId}/file-requests`, { type, path }),
      get: (sessionId: string, reqId: string) =>
        // 'claimed' means the helper has picked it up and is working on it
        // (see worker/src/routes/sessions.ts's GET .../file-requests/next) --
        // pollFileRequest above already treats anything but completed/failed
        // as "still waiting," so no caller here needs to branch on it.
        request<{ status: 'pending' | 'claimed' | 'completed' | 'failed'; result: any; error: string | null }>(
          'GET', `/v1/sessions/${sessionId}/file-requests/${reqId}`,
        ),
    },
    files: {
      // A dedicated inline fetch (not the generic uploadFile helper above)
      // since this needs the same X-File-Name/X-File-Size headers
      // Application Components' own upload call already established, which
      // uploadFile doesn't set.
      upload: async (sessionId: string, file: File): Promise<{ id: string }> => {
        const res = await fetch(`${baseUrl}/v1/sessions/${sessionId}/files/upload`, {
          method: 'POST',
          headers: {
            'Authorization': `Bearer ${token()}`,
            'Content-Type': file.type || 'application/octet-stream',
            'X-File-Name': encodeURIComponent(file.name),
            'X-File-Size': String(file.size),
          },
          body: file,
        });
        if (!res.ok) throw new Error(`${res.status}: ${await res.text().catch(() => res.statusText)}`);
        return res.json();
      },
      download: (sessionId: string, reqId: string, filename: string) =>
        downloadFile(`/v1/sessions/${sessionId}/files/${reqId}/download`, filename),
    },
  },
  reports: {
    // On-demand CSV only, v1 -- see worker/src/routes/admin/reports.ts.
    download: (type: 'device-inventory' | 'patch-compliance' | 'alert-history', params: Record<string, string | undefined>) => {
      const qs = new URLSearchParams();
      for (const [k, v] of Object.entries(params)) if (v) qs.set(k, v);
      const query = qs.toString();
      return downloadFile(`/v1/admin/reports/${type}${query ? `?${query}` : ''}`, `${type}.csv`);
    },
  },
};
