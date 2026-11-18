import { describe, expect, it } from 'vitest';
import { api, ApiError, loadSession } from './api';
import { mockFetch } from './test/fetch';

describe('api', () => {
  it('sends the CSRF token from the session on writes only', async () => {
    const calls = mockFetch({
      'GET /api/session': () => ({ json: { subject: 's1', name: 'Carlos', csrf: 'tok-1' } }),
      'POST /api/agents/felix/assign': () => ({ status: 204 }),
      'GET /api/matrix': () => ({ json: { agents: [], skills: [], cells: {} } }),
    });
    await loadSession();
    await api.assign('felix', ['kit/alpha']);
    await api.matrix();
    const write = calls.find((c) => c.method === 'POST')!;
    expect(write.headers['X-Skills-CSRF']).toBe('tok-1');
    expect(write.body).toEqual({ skills: ['kit/alpha'] });
    const read = calls.find((c) => c.url === '/api/matrix')!;
    expect(read.headers['X-Skills-CSRF']).toBeUndefined();
  });

  it('surfaces the server message and refreshes the token after csrf_failed', async () => {
    let n = 0;
    const calls = mockFetch({
      'GET /api/session': () => ({ json: { subject: 's', name: '', csrf: `tok-${++n}` } }),
      'POST /api/agents': () => ({ status: 403, json: { error: { code: 'csrf_failed', message: 'Reload and try again.' } } }),
    });
    await loadSession();
    const err = await api.addAgent('oli').catch((e) => e);
    expect(err).toBeInstanceOf(ApiError);
    expect(err.code).toBe('csrf_failed');
    expect(err.message).toBe('Reload and try again.');
    // One write, never retried; the session was fetched again.
    expect(calls.filter((c) => c.method === 'POST')).toHaveLength(1);
    expect(calls.filter((c) => c.url === '/api/session')).toHaveLength(2);
  });

  it('encodes path parts', async () => {
    const calls = mockFetch({
      'GET /api/skills/kit/my.skill/file': () => ({ json: { skill: 'kit/my.skill', path: 'a b.md', text: 'x', binary: false, size: 1, truncated: false } }),
    });
    await api.file('kit', 'my.skill', 'a b.md');
    expect(calls[0].url).toBe('/api/skills/kit/my.skill/file?path=a%20b.md');
  });
});
