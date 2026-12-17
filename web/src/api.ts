// Client for the skills-mcp browser API (docs/browser-api.md).

export type SourceStatus = 'serving' | 'never_synced' | 'scan_pending' | 'scan_failed' | 'flagged';
export type SourceKind = 'internal' | 'github';

export type SkillFile = { path: string; size: number; sha256: string };
export type SkillView = {
  key: string;
  name: string;
  description: string;
  dir: string;
  category: string;
  tags: string[];
  files: SkillFile[];
};
export type Finding = { file: string; category: string; evidence: string; explanation: string };
export type ScanResult = { skill: string; verdict: 'clean' | 'flagged'; findings: Finding[] };

export type InvalidSkill = { dir: string; name?: string; problems: string[] };

export type Source = {
  id: string;
  kind: SourceKind;
  url: string;
  branch: string;
  subdir: string;
  has_token: boolean;
  status: SourceStatus;
  head_sha: string;
  serving_sha: string;
  scan_state: '' | 'not_needed' | 'pending' | 'clean' | 'flagged' | 'failed';
  approved_by?: string;
  last_poll_at: string;
  last_sync_at: string;
  commit_at: string;
  poll_every_seconds: number;
  last_error: string;
  skills: SkillView[];
  /** Skills at the head that failed validation and are not served. */
  invalid_skills?: InvalidSkill[];
  scan?: { model: string; results: ScanResult[] };
  scan_error?: string;
};

export type SourceInput = {
  id: string;
  kind?: SourceKind;
  url: string;
  branch: string;
  subdir?: string;
  token?: string;
};

export type MatrixSkill = {
  key: string;
  source: string;
  name: string;
  description: string;
  category: string;
  tags: string[] | null;
  serving: boolean;
  status: SourceStatus;
};
export type Matrix = {
  agents: string[];
  skills: MatrixSkill[];
  cells: Record<string, string[]>;
  invalid?: (InvalidSkill & { source: string })[];
};

export type Agent = {
  id: string;
  added_by?: string;
  first_seen_at: string;
  last_seen_at: string;
  assigned: string[];
  served: string[];
};
export type SkillFileContent = {
  skill: string;
  path: string;
  text?: string;
  binary: boolean;
  size: number;
  truncated: boolean;
};
export type Activity = { id: number; at: string; principal: string; action: string; detail: string };
export type Session = { subject: string; name: string; csrf: string };

export class ApiError extends Error {
  readonly status: number;
  readonly code: string;
  constructor(status: number, code: string, message: string) {
    super(message);
    this.name = 'ApiError';
    this.status = status;
    this.code = code;
  }
}

// ConflictError is the stale-head conflict answer, and the one error whose body is not the
// usual envelope: it carries the heads that are current now. Keeping them on
// the error is what lets an editor say "this changed since you opened it", name
// what moved, and reload, instead of showing a bare message.
export class ConflictError extends ApiError {
  readonly compositionRev: number;
  readonly segments: Record<string, number>;
  constructor(compositionRev: number, segments: Record<string, number>) {
    super(409, 'conflict', describeConflict(compositionRev, segments));
    this.name = 'ConflictError';
    this.compositionRev = compositionRev;
    this.segments = segments;
  }
}

export function describeConflict(rev: number, segments: Record<string, number>): string {
  const moved = Object.entries(segments)
    .map(([id, r]) => id + ' is now at revision ' + r)
    .join('; ');
  return 'It is now at revision ' + rev + (moved ? '; ' + moved + '.' : '.');
}

export const isConflict = (err: unknown): err is ConflictError => err instanceof ConflictError;

let csrfToken = '';

// request is exported for the instruction client in instructionsApi.ts, so
// both share the CSRF header, the no-retry rule and the ApiError shape.
export async function request<T>(method: string, path: string, body?: unknown): Promise<T> {
  const headers: Record<string, string> = { Accept: 'application/json' };
  if (method !== 'GET') {
    headers['Content-Type'] = 'application/json';
    headers['X-Skills-CSRF'] = csrfToken;
  }
  const res = await fetch(path, {
    method,
    headers,
    credentials: 'same-origin',
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  if (res.status === 204) {
    return undefined as T;
  }
  let data: unknown = null;
  try {
    data = await res.json();
  } catch {
    data = null;
  }
  if (!res.ok) {
    // A conflict is the one body that is not the usual envelope: it carries the
    // heads that are current now, so the editor can say what moved and
    // reload instead of showing a bare message.
    if (res.status === 409 && (data as { error?: unknown } | null)?.error === 'conflict') {
      const d = data as { composition_rev?: number; segments?: Record<string, number> };
      throw new ConflictError(d.composition_rev ?? 0, d.segments ?? {});
    }
    const err = (data as { error?: { code?: string; message?: string } } | null)?.error;
    const code = err?.code ?? 'internal';
    if (code === 'csrf_failed') {
      // Refresh the token so the person's next attempt works. Never retry the
      // write automatically.
      await loadSession().catch(() => undefined);
    }
    throw new ApiError(res.status, code, err?.message ?? `Request failed (${res.status})`);
  }
  return data as T;
}

const enc = encodeURIComponent;

export async function loadSession(): Promise<Session> {
  const s = await request<Session>('GET', '/api/session');
  csrfToken = s.csrf;
  return s;
}

export const api = {
  sources: () => request<{ sources: Source[] }>('GET', '/api/sources').then((r) => r.sources),
  source: (id: string) => request<{ source: Source }>('GET', `/api/sources/${enc(id)}`).then((r) => r.source),
  addSource: (input: SourceInput) =>
    request<{ source: Source }>('POST', '/api/sources', input).then((r) => r.source),
  updateSource: (id: string, input: SourceInput) =>
    request<{ source: Source }>('PUT', `/api/sources/${enc(id)}`, input).then((r) => r.source),
  removeSource: (id: string) => request<void>('DELETE', `/api/sources/${enc(id)}`),
  refreshSource: (id: string) =>
    request<{ source: Source }>('POST', `/api/sources/${enc(id)}/refresh`, {}).then((r) => r.source),
  refreshAll: () => request<{ sources: Source[] }>('POST', '/api/refresh', {}).then((r) => r.sources),
  approve: (id: string, commit: string) =>
    request<{ source: Source }>('POST', `/api/sources/${enc(id)}/approve`, { commit }).then((r) => r.source),
  rescan: (id: string) =>
    request<{ source: Source }>('POST', `/api/sources/${enc(id)}/rescan`, {}).then((r) => r.source),
  matrix: () => request<Matrix>('GET', '/api/matrix'),
  file: (source: string, name: string, path: string) =>
    request<SkillFileContent>(
      'GET',
      `/api/skills/${enc(source)}/${enc(name)}/file?path=${enc(path)}`,
    ),
  agents: () => request<{ agents: Agent[] }>('GET', '/api/agents').then((r) => r.agents),
  addAgent: (id: string) => request<void>('POST', '/api/agents', { id }),
  removeAgent: (id: string) => request<void>('DELETE', `/api/agents/${enc(id)}`),
  assign: (agent: string, skills: string[]) =>
    request<void>('POST', `/api/agents/${enc(agent)}/assign`, { skills }),
  unassign: (agent: string, skills: string[]) =>
    request<void>('POST', `/api/agents/${enc(agent)}/unassign`, { skills }),
  // names maps principals to the display name the gateway last gave them.
  activity: (limit = 100) =>
    request<{ activity: Activity[]; names?: Names }>('GET', `/api/activity?limit=${limit}`).then((r) => ({
      activity: r.activity,
      names: r.names ?? {},
    })),
  // activityPage reads one page, newest first. Pass the previous page's
  // nextBefore as before for older records; nextBefore is absent at the end.
  activityPage: (q: ActivityPageQuery) => {
    const p = new URLSearchParams({ limit: String(q.limit ?? 100) });
    if (q.before) p.set('before', String(q.before));
    if (q.text?.trim()) p.set('q', q.text.trim());
    if (q.action) p.set('action', q.action);
    if (q.principal) p.set('principal', q.principal);
    return request<{ activity: Activity[]; next_before?: number; names?: Names }>('GET', `/api/activity?${p}`).then((r) => ({
      activity: r.activity,
      nextBefore: r.next_before,
      names: r.names ?? {},
    }));
  },
};

export type Names = Record<string, string>;

// ActivityPageQuery is every GET /api/activity parameter. The Activity
// screen's filters are typed against it, so a filter field the request does
// not send is a type error rather than a silent no-op.
export type ActivityPageQuery = { limit?: number; before?: number; text?: string; action?: string; principal?: string };

export function errorMessage(err: unknown): string {
  if (err instanceof Error) return err.message;
  return 'Something went wrong.';
}
