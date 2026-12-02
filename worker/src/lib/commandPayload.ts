// Command payloads are instructions to the agent and can carry secrets it
// needs. Anything returned to a dashboard user goes through here first.

// open_session is an allow-list: ws_url and report_token are credentials for
// the live session, and a field added later stays hidden until listed.
const OPEN_SESSION_VISIBLE = ['session_id', 'session_type', 'tcp_port', 'elevated', 'target_session_id', 'monitor', 'require_consent'];

export function redactCommandPayload(type: string, payload: string): string {
  if (type !== 'open_session' && type !== 'network_scan') return payload;
  let parsed: Record<string, unknown>;
  try {
    parsed = JSON.parse(payload);
  } catch {
    return '{}';
  }
  // network_scan carries Company Variable secrets (SNMP community, SSH
  // password), which are admin-only everywhere else.
  const visible = type === 'open_session' ? OPEN_SESSION_VISIBLE : ['cidr_ranges'];
  return JSON.stringify(Object.fromEntries(Object.entries(parsed ?? {}).filter(([key]) => visible.includes(key))));
}
