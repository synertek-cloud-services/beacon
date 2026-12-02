import { env } from 'cloudflare:workers';
import { afterEach, beforeAll, describe, expect, it } from 'vitest';
import worker from '../src/index';
import { sha256hex } from '../src/lib/crypto';

const NOW = Math.floor(Date.now() / 1000);
const ADMIN = 'sa-admin-secret';
const READONLY = 'sa-readonly-token';

const testEnv = () => ({ ...env, ADMIN_SECRET: ADMIN, WORKER_URL: 'https://beacon.test' }) as typeof env;

function call(path: string, init: RequestInit = {}) {
  return worker.fetch(new Request(`https://beacon.test${path}`, init), testEnv());
}
const bearer = (token: string) => ({ Authorization: `Bearer ${token}` });

beforeAll(async () => {
  await env.DB.batch([
    env.DB.prepare(`INSERT INTO companies(id,name,auto_approve_default,privacy_mode_default,status,created_at) VALUES(?,?,?,?,?,?)`)
      .bind('sa-co', 'SA Co', 1, 0, 'active', NOW),
    env.DB.prepare(`INSERT INTO enrollment_tokens(id,company_id,token_hash,agent_type,use_count,created_at,created_by) VALUES(?,?,?,?,?,?,?)`)
      .bind('sa-tok', 'sa-co', 'sa-h', 'windows', 0, NOW, 'test'),
    env.DB.prepare(`INSERT INTO devices(id,company_id,enrollment_token_id,agent_type,device_credential_hash,status,hostname,os_type,created_at) VALUES(?,?,?,?,?,?,?,?,?)`)
      .bind('sa-dev', 'sa-co', 'sa-tok', 'windows', 'sa-x', 'approved', 'SA', 'windows', NOW),
    env.DB.prepare(`INSERT INTO users(id,email,role,auth_source,status,created_at,updated_at,created_by) VALUES(?,?,?,?,?,?,?,?)`)
      .bind('sa-ro', 'ro@example.test', 'readonly', 'local', 'active', NOW, NOW, 'test'),
    env.DB.prepare(`INSERT INTO user_sessions(id,user_id,token_hash,created_at,expires_at,last_used_at) VALUES(?,?,?,?,?,?)`)
      .bind('sa-us', 'sa-ro', await sha256hex(READONLY), NOW, NOW + 3600, NOW),
  ]);
});

const sockets: WebSocket[] = [];

afterEach(async () => {
  // Every test uses its own session, hence its own relay object, so closing
  // the test's sockets is enough.
  for (const socket of sockets.splice(0)) socket.close(1000, 'test complete');
});

async function openSession(type: 'shell' | 'screen_share' = 'screen_share') {
  const res = await call('/v1/sessions', {
    method: 'POST',
    headers: { ...bearer(ADMIN), 'content-type': 'application/json' },
    body: JSON.stringify({ device_id: 'sa-dev', company_id: 'sa-co', session_type: type }),
  });
  expect(res.status).toBe(200);
  const body = await res.json<{ session_id: string; client_ws_url: string }>();
  const row = await env.DB.prepare(`SELECT payload FROM commands WHERE type = 'open_session' AND payload LIKE ?`)
    .bind(`%${body.session_id}%`).first<{ payload: string }>();
  const payload = JSON.parse(row!.payload) as { ws_url: string; report_token?: string };
  return { id: body.session_id, clientUrl: body.client_ws_url, agentUrl: payload.ws_url, reportToken: payload.report_token };
}

async function upgrade(wsUrl: string) {
  const url = new URL(wsUrl);
  const res = await call(url.pathname + url.search, { headers: { Upgrade: 'websocket' } });
  if (res.webSocket) {
    res.webSocket.accept();
    sockets.push(res.webSocket);
  }
  return res.status;
}

const ageSession = (id: string, seconds: number) =>
  env.DB.prepare('UPDATE sessions SET created_at = ? WHERE id = ?').bind(NOW - seconds, id).run();

describe('relay WebSocket credentials', () => {
  it.each(['shell', 'screen_share'] as const)('connects both ends with the issued URLs (%s)', async (type) => {
    const s = await openSession(type);
    expect(await upgrade(s.clientUrl)).toBe(101);
    expect(await upgrade(s.agentUrl)).toBe(101);
  });

  it('refuses an agent with no token, a wrong token, or the client token', async () => {
    const s = await openSession();
    const bare = `https://beacon.test/v1/sessions/${s.id}/ws?role=agent`;
    expect(await upgrade(bare)).toBe(401);
    expect(await upgrade(`${bare}&auth=wrong`)).toBe(401);
    expect(await upgrade(`${bare}&auth=${new URL(s.clientUrl).searchParams.get('auth')}`)).toBe(401);
  });

  it('refuses a session id that was never created', async () => {
    expect(await upgrade(`https://beacon.test/v1/sessions/${crypto.randomUUID()}/ws?role=agent&auth=x`)).toBe(401);
  });

  it('refuses a second socket for a role that is already connected', async () => {
    const s = await openSession();
    expect(await upgrade(s.agentUrl)).toBe(101);
    expect(await upgrade(s.agentUrl)).toBe(409);
    expect(await upgrade(s.clientUrl)).toBe(101);
    expect(await upgrade(s.clientUrl)).toBe(409);
  });

  it('refuses either end after the connect window', async () => {
    const s = await openSession();
    await ageSession(s.id, 16 * 60);
    expect(await upgrade(s.agentUrl)).toBe(401);
    expect(await upgrade(s.clientUrl)).toBe(401);
  });
});

describe('report token expiry', () => {
  const poll = (id: string, token: string, endpoint: string) =>
    call(`/v1/sessions/${id}/${endpoint}`, { headers: bearer(token) }).then((r) => r.status);

  it('works during a long session and stops after a day', async () => {
    const s = await openSession();
    for (const endpoint of ['switch-monitor', 'file-requests/next']) {
      await ageSession(s.id, 23 * 3600);
      expect(await poll(s.id, s.reportToken!, endpoint)).toBe(200);
      await ageSession(s.id, 25 * 3600);
      expect(await poll(s.id, s.reportToken!, endpoint)).toBe(401);
    }
  });
});

describe('direct-command history redaction', () => {
  it('hides session credentials and discovery secrets from readonly users', async () => {
    const s = await openSession();
    await env.DB.prepare(`INSERT INTO commands(id,device_id,company_id,type,payload,status,created_at) VALUES(?,?,?,?,?,?,?)`)
      .bind('sa-scan', 'sa-dev', 'sa-co', 'network_scan',
        JSON.stringify({ cidr_ranges: ['10.0.0.0/24'], snmp: { community: 'sa-community' }, ssh: { username: 'u', password: 'sa-password' } }),
        'completed', NOW).run();

    const res = await call('/v1/admin/devices/sa-dev/commands', { headers: bearer(READONLY) });
    expect(res.status).toBe(200);
    const text = await res.text();
    for (const secret of [new URL(s.agentUrl).searchParams.get('auth')!, s.reportToken!, 'ws_url', 'sa-community', 'sa-password']) {
      expect(text).not.toContain(secret);
    }
    expect(text).toContain(s.id);
    expect(text).toContain('10.0.0.0/24');
  });
});
