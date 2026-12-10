// Stub of the skills-mcp browser API: just enough of it for the instruction
// screens, so one Playwright case can drive the real built app through a real
// browser without a Go service, a database or a gateway session.
//
// It is deliberately small and deliberately stateful: a revert changes what the
// next read returns, so the case proves the screen re-reads after writing
// instead of only proving that a button was clicked.
import { createServer } from 'node:http';
import { readFile, stat } from 'node:fs/promises';
import { extname, join, normalize } from 'node:path';

const DIST = new URL('../dist/', import.meta.url).pathname;
const PORT = Number(process.env.E2E_PORT ?? 4317);

const CONFIG = {
  docs: {
    agents: { unit: 'utf8_bytes', max: 32768, warn: 24576, min_body: 256 },
    soul: { unit: 'utf16_code_units', max: 16000, warn: 12000, min_body: 32 },
    identity: { unit: 'utf16_code_units', max: 16000, warn: 12000, min_body: 32 },
    user: { unit: 'utf16_code_units', max: 16000, warn: 12000, min_body: 32 },
  },
  doc_order: ['agents', 'soul', 'identity', 'user'],
  persona_docs: ['soul', 'identity', 'user'],
  body_max: 32768,
  persona_total_max: 40000,
  note_max: 200,
  title_max: 80,
  page_default: 50,
  segment_id_pattern: '^[a-z0-9][a-z0-9-]{1,47}$',
};

const DIFF = {
  from_seq: 10, to_seq: 11, equal: false, additions: 2, deletions: 1,
  lines: [
    { kind: '-', line: 4, text: 'Deploy only from the runner.' },
    { kind: '+', line: 4, text: 'Deploy only from the runner, after the checks pass.' },
    { kind: '+', line: 5, text: 'Never deploy from a laptop.' },
  ],
  text: '',
};

const queued = () => ({
  rev: 4, agent: 'felix', doc: 'agents', author: 'agent:felix', author_kind: 'agent',
  note: 'tightened the deploy rule', reviewed_by: '', reviewed_at: '0001-01-01T00:00:00Z',
  created_at: new Date(Date.now() - 86400000).toISOString(), render_seq: 11, items: 3,
  managed: true, size: 1200, diff: DIFF,
});

// state is what makes the case meaningful: the queue holds one agent change,
// and a revert takes it away and moves the composition's head. calls records
// what the browser actually sent, so the test can read the request back.
const state = { compRev: 6, queue: [queued()], calls: [] };

const composition = () => ({
  agent: 'felix', doc: 'agents', managed: true, comp_rev: state.compRev,
  items: [{ kind: 'block', id: '0190aa00-0000-7000-8000-000000000001', title: 'Ship notes', body: 'Cite the file and line.' }],
  unit: 'utf8_bytes', limit: 32768, warn: 24576,
  render: { seq: 11, comp_rev: state.compRev, cause: 'composition', cause_ref: 'felix/agents@' + state.compRev, size: 1200, digest: 'abc', created_at: new Date().toISOString(), text: '# AGENTS.md' },
  last_read_seq: 11, last_read_at: new Date().toISOString(),
});

const TYPES = { '.html': 'text/html', '.js': 'text/javascript', '.css': 'text/css', '.svg': 'image/svg+xml', '.png': 'image/png', '.json': 'application/json', '.woff2': 'font/woff2' };

function json(res, code, body) {
  const text = JSON.stringify(body);
  res.writeHead(code, { 'Content-Type': 'application/json', 'Content-Length': Buffer.byteLength(text) });
  res.end(text);
}

// route answers one API call. Path matching is by shape, the same way the Go
// mux matches these paths, so a renamed route would fail here too.
function route(method, pathname) {
  if (method === 'GET' && pathname === '/api/session') return 'session';
  if (method === 'GET' && pathname === '/api/instructions/config') return 'config';
  if (method === 'GET' && pathname === '/api/agents') return 'agents';
  if (method === 'GET' && pathname === '/api/compositions/felix/agents') return 'composition';
  if (method === 'POST' && pathname === '/api/instructions/preview') return 'preview';
  if (method === 'GET' && pathname === '/api/instructions/review') return 'review';
  if (method === 'GET' && pathname === '/api/instructions/status') return 'status';
  if (method === 'GET' && pathname === '/__calls') return 'calls';
  if (method === 'POST' && pathname === '/__reset') return 'reset';
  const parts = pathname.split('/').filter(Boolean);
  // /api/compositions/{agent}/{doc}/revisions | /revert | /revisions/{rev}/review
  if (parts[0] === 'api' && parts[1] === 'compositions' && parts.length >= 4) {
    if (method === 'GET' && parts[4] === 'revisions') return 'revisions';
    if (method === 'POST' && parts[4] === 'revert') return 'revert';
    if (method === 'POST' && parts[4] === 'revisions' && parts[6] === 'review') return 'reviewed';
  }
  return null;
}

function api(req, res, url, body) {
  const name = route(req.method, url.pathname);
  state.calls.push({ method: req.method, path: url.pathname, query: Object.fromEntries(url.searchParams), body });
  switch (name) {
    case 'session': return json(res, 200, { subject: 'carlos', name: 'Carlos', csrf: 'e2e-token' });
    case 'config': return json(res, 200, CONFIG);
    case 'agents': return json(res, 200, { agents: [{ id: 'felix', first_seen_at: '', last_seen_at: '', assigned: [], served: [] }] });
    case 'status':
      return json(res, 200, { items: [{
        agent: 'felix', doc: 'agents', managed: true, comp_rev: state.compRev, seq: 11, digest: 'abc',
        size: 1200, unit: 'utf8_bytes', limit: 32768, warn: 24576, read_seq: 11,
        read_at: new Date().toISOString(), render_at: new Date().toISOString(),
        stale: false, unreviewed: state.queue.length,
      }] });
    case 'composition': return json(res, 200, composition());
    case 'preview':
      return json(res, 200, { text: '# AGENTS.md', digest: 'abc', size: 1200, unit: 'utf8_bytes', limit: 32768, warn: 24576, seq: 11, changed: false, errors: [] });
    case 'review': {
      // One page of the queue plus the queue's total, which is what the tab
      // badge shows.
      const limit = Number(url.searchParams.get('limit') ?? 50);
      return json(res, 200, { revisions: state.queue.slice(0, limit), count: state.queue.length });
    }
    // The head a revert must be based on (D18). The screen reads this rather
    // than assuming the queue row it is showing is current.
    case 'revisions':
      // Newest first. The head is ahead of the queue entry on purpose: that is
      // what makes the screen ask before reverting past it.
      return json(res, 200, { items: [
        { rev: state.compRev, author: 'human:carlos', author_kind: 'human', note: 'tightened the review rule', reviewed_by: '', reviewed_at: '', created_at: new Date().toISOString(), render_seq: 12, items: 3 },
        { rev: state.compRev - 1, author: 'agent:oli', author_kind: 'agent', note: 'added the deploy rule', reviewed_by: '', reviewed_at: '', created_at: new Date().toISOString(), render_seq: 11, items: 3 },
      ] });
    case 'revert': {
      const gone = state.queue.shift();
      state.compRev += 1;
      return json(res, 200, {
        comp_rev: state.compRev, render: 13, size: 1200, digest: 'def', render_added: true,
        changed: [{ agent: gone ? gone.agent : 'felix', doc: 'agents', seq: 13, size: 1200 }],
      });
    }
    case 'reviewed':
      state.queue = [];
      return json(res, 200, { agent: 'felix', doc: 'agents', rev: 4, reviewed: true });
    case 'calls': return json(res, 200, { calls: state.calls });
    case 'reset':
      state.compRev = 6;
      state.calls = [];
      state.queue = [queued()];
      return json(res, 200, { ok: true });
    default: return json(res, 404, { error: { code: 'not_found', message: 'no route ' + req.method + ' ' + url.pathname } });
  }
}

const server = createServer(async (req, res) => {
  const url = new URL(req.url ?? '/', 'http://127.0.0.1');
  let body;
  if (req.method !== 'GET') {
    const chunks = [];
    for await (const c of req) chunks.push(c);
    const raw = Buffer.concat(chunks).toString('utf8');
    try { body = raw ? JSON.parse(raw) : undefined; } catch { body = raw; }
  }
  if (url.pathname.startsWith('/api/') || url.pathname.startsWith('/__')) return api(req, res, url, body);
  const file = normalize(url.pathname === '/' ? '/index.html' : url.pathname).replace(/^\.\/+/, '');
  try {
    const path = join(DIST, file);
    if (!(await stat(path)).isFile()) throw new Error('missing');
    const data = await readFile(path);
    res.writeHead(200, { 'Content-Type': TYPES[extname(path)] ?? 'application/octet-stream' });
    res.end(data);
  } catch {
    // A single-page app: anything else is the shell.
    const data = await readFile(join(DIST, 'index.html')).catch(() => null);
    if (!data) { res.writeHead(500).end('run pnpm build first'); return; }
    res.writeHead(200, { 'Content-Type': 'text/html' });
    res.end(data);
  }
});

server.listen(PORT, '127.0.0.1', () => console.log('e2e stub on http://127.0.0.1:' + PORT));
