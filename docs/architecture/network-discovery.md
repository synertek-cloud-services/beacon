# Network discovery

Architecture reference for Beacon, split out of the former `CLAUDE.md` so agents load it only when working on this area. Index: `AGENTS.md`.

## Network Discovery

Live-host sweep (ping + ARP table cross-reference), plus optional credentialed SNMP/SSH fingerprinting on top (issue #78, migration `0076`). Deliberately reduced from full Datto parity: list only, no new alert channel, one probe device per company.

### Architecture
Dispatched through the existing `commands` table (`type: 'network_scan'`), not the check-in wire protocol — a direct lesson from a real production incident where a wire-field rename broke check-in fleet-wide. `dispatchDueDiscoveryScans` (cron) inserts a command targeted at a company's designated probe device once `scan_interval_minutes` has elapsed; the agent JSON-encodes its result straight into `CommandResult.Stdout`; `checkin.ts`'s existing `pending_command_results` loop gained one branch to parse and upsert it.

### Tables (migration `0062`, extended `0076`)
`network_discovery_configs` — one row per company, `probe_device_id` FK, `cidr_ranges` (JSON array, capped at `/20` both client- and agent-side), `scan_interval_minutes` (default 360), plus `snmp_enabled`/`ssh_enabled` toggles (no credential columns here — see below). `discovered_devices` — keyed by `(company_id, ip_address)` (not MAC — simpler upsert, known DHCP-reassignment tradeoff), `mac_address`/`hostname`/`open_ports`/`snmp_sys_descr`/`snmp_sys_name`/`ssh_banner`/`ssh_os_info` all nullable and never blanked by a scan that finds nothing new, `dismissed` to quiet a recognized device. No automatic correlation against already-enrolled Beacon devices.

### Worker / Agent
`dispatchDueDiscoveryScans` re-verifies the probe device before dispatching. `POST .../discovery` validates `probe_device_id` belongs to the company, is `approved`, and isn't a laptop. `agent/internal/discovery.Scan()` — bounded-concurrency (32 workers) fast ping sweep, one `arp -a`/`ip neigh show` dump, best-effort reverse DNS, all bounded to 4096 total addresses and a 5-minute budget. Credentialed enrichment (16 workers, only against already-alive hosts, only for enabled protocols) runs SNMP v1/v2c (`gosnmp`, `sysDescr.0`/`sysName.0` only — fixed OIDs, not a builder) and SSH password-only (`golang.org/x/crypto/ssh`, `ssh.InsecureIgnoreHostKey()`, fixed `uname -a` command). Credentials come from fixed Company-Variable keys (`CV_SNMP_COMMUNITY`, `CV_SSH_USERNAME`, `CV_SSH_PASSWORD`) — a protocol enabled without its credential is silently skipped, not a hard failure. Port-gating (a real `net.DialTimeout` for SSH; the credentialed GET request itself for connectionless SNMP) happens before any credentialed attempt reaches a real auth handshake.

### Dashboard
`CompaniesPage.vue`'s Discovery tab: Scan Configuration (probe device select, CIDR inputs, interval, enabled toggle, Scan Now) + Discovered Devices table (IP/MAC/Hostname/Open Ports/Fingerprint/First-Last Seen/Times Seen/Dismiss/Delete).

**Explicitly out of scope**: WinRM, SSH key-based auth, custom OID/command configuration, ports beyond 22/161, automatic vendor/model parsing of raw `sysDescr`, per-target-host protocol selection.
