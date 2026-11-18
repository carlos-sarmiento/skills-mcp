import { vi } from 'vitest';

export type Call = { method: string; url: string; headers: Record<string, string>; body: unknown };

// mockFetch answers requests from a route table keyed by "METHOD /path" and
// records every call.
export function mockFetch(routes: Record<string, (body: unknown) => { status?: number; json?: unknown }>) {
  const calls: Call[] = [];
  const fn = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = String(input);
    const method = init?.method ?? 'GET';
    const body = init?.body ? JSON.parse(String(init.body)) : undefined;
    calls.push({ method, url, headers: (init?.headers ?? {}) as Record<string, string>, body });
    const path = url.split('?')[0];
    const handler = routes[`${method} ${path}`];
    if (!handler) {
      return new Response(JSON.stringify({ error: { code: 'not_found', message: `no route ${method} ${path}` } }), { status: 404 });
    }
    const out = handler(body);
    const status = out.status ?? 200;
    if (status === 204) return new Response(null, { status: 204 });
    return new Response(JSON.stringify(out.json ?? {}), { status, headers: { 'Content-Type': 'application/json' } });
  });
  vi.stubGlobal('fetch', fn);
  return calls;
}
