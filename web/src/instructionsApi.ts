// Client for the composed-instruction routes (docs/browser-api.md).
// The screens hold no limit of their own: every number comes from config, so
// the browser can never disagree with the server about what is too big.

import { request } from './api';

export type Doc = 'agents' | 'soul' | 'identity' | 'user';

export type Item =
  | { kind: 'segment'; segment: string }
  | { kind: 'override'; segment: string; body: string; fork_rev: number }
  | { kind: 'block'; id: string; title: string; body: string };

// An item as the composition route returns it: the item plus the shared side it
// points at, so a drift pill and a side-by-side diff need no request per item.
export type EnrichedItem = Item & {
  title?: string;
  shared_rev?: number;
  shared_body?: string;
  drift?: number;
};

export type LimitViolation = {
  agent: string;
  doc: string;
  segment?: string;
  size: number;
  limit: number;
  kind: 'max' | 'min_body' | 'total' | 'body';
  unit: string;
};

export type DocLimits = { unit: string; max: number; warn: number; min_body: number };

export type InstructionConfig = {
  docs: Record<Doc, DocLimits>;
  doc_order: Doc[];
  persona_docs: Doc[];
  body_max: number;
  persona_total_max: number;
  note_max: number;
  title_max: number;
  page_default: number;
  segment_id_pattern: string;
};

export type Mutation = {
  comp_rev: number;
  segment_rev?: number;
  render: number;
  size: number;
  digest: string;
  render_added: boolean;
  changed: { agent: string; doc: string; seq: number; size: number }[];
  violations?: LimitViolation[];
};

export type SegmentRow = {
  id: string;
  title: string;
  rev: number;
  archived: boolean;
  references: number;
  overrides: number;
  size: number;
  created_at: string;
  global: boolean; // a shared rule added to every agent's AGENTS.md
};

export type SegmentRevision = {
  segment_id: string;
  rev: number;
  body: string;
  author: string;
  promoted_from: string;
  created_at: string;
};

export type SegmentOverride = {
  agent: string;
  doc: Doc;
  comp_rev: number;
  fork_rev: number;
  drift: number;
  size: number;
  body: string;
  managed: boolean;
};

export type SegmentDetail = {
  id: string;
  title: string;
  rev: number;
  archived: boolean;
  references: number;
  override_count: number;
  size: number;
  body: string;
  revisions: SegmentRevision[];
  overrides: SegmentOverride[];
  followers: { agent: string; doc: Doc; comp_rev: number; managed: boolean }[];
  global: boolean;
};

// One stored render, as /diff answers it. It carries the whole text as well as
// the head, so a screen can show either side whole beside the diff.
export type RenderRow = {
  agent_id: string;
  doc: Doc;
  seq: number;
  comp_rev: number;
  cause: string;
  cause_ref: string;
  text: string;
  digest: string;
  size: number;
  created_at: string;
};

export type RenderHead = {
  seq: number;
  comp_rev: number;
  cause: 'composition' | 'segment' | 'promote' | 'revert';
  cause_ref: string;
  size: number;
  digest: string;
  created_at: string;
};

export type Composition = {
  agent: string;
  doc: Doc;
  managed: boolean;
  comp_rev: number;
  items: EnrichedItem[];
  unit: string;
  limit: number;
  warn: number;
  render: RenderHead & { text: string };
  last_read_seq: number;
  last_read_at: string;
};

export type RevisionRow = {
  rev: number;
  author: string;
  author_kind: 'human' | 'agent' | 'import' | 'revert' | 'promote';
  note: string;
  reviewed_by: string;
  reviewed_at: string;
  created_at: string;
  render_seq: number;
  items: number;
};

export type DiffLine = { kind: '+' | '-' | ' '; line: number; text: string };
export type Diff = {
  from_seq: number;
  to_seq: number;
  equal: boolean;
  additions: number;
  deletions: number;
  lines: DiffLine[];
  text: string;
};

export type ReviewEntry = RevisionRow & {
  agent: string;
  doc: Doc;
  diff: Diff;
  size: number;
  managed: boolean;
};

export type StatusRow = {
  agent: string;
  doc: Doc;
  managed: boolean;
  comp_rev: number;
  seq: number;
  digest: string;
  size: number;
  unit: string;
  limit: number;
  warn: number;
  read_seq: number;
  read_at: string;
  render_at: string;
  stale: boolean;
  unreviewed: number;
};

export type Candidate = {
  title: string;
  reason: 'body' | 'title';
  size: number;
  agents: number;
  items: { agent: string; doc: Doc; block_id: string; title: string; size: number }[];
};

export type PreviewResult = {
  text: string;
  digest: string;
  size: number;
  unit: string;
  limit: number;
  warn: number;
  seq: number;
  changed: boolean;
  errors: string[];
  violations?: LimitViolation[];
};

export type Page<T> = { items: T[]; next_cursor?: string };

const enc = encodeURIComponent;

// page builds the two paging parameters the list routes take. An empty cursor
// is left out, so a first page's URL stays short.
function page(limit?: number, cursor?: string): string {
  const p = new URLSearchParams();
  if (limit) p.set('limit', String(limit));
  if (cursor) p.set('cursor', cursor);
  const q = p.toString();
  return q ? '?' + q : '';
}

const comp = (agent: string, doc: Doc): string =>
  '/api/compositions/' + enc(agent) + '/' + enc(doc);

export const instructionsApi = {
  config: () => request<InstructionConfig>('GET', '/api/instructions/config'),

  segments: (limit?: number, cursor?: string) =>
    request<Page<SegmentRow>>('GET', '/api/segments' + page(limit, cursor)),
  segment: (id: string) => request<SegmentDetail>('GET', '/api/segments/' + enc(id)),
  segmentRevision: (id: string, rev: number) =>
    request<SegmentRevision>('GET', '/api/segments/' + enc(id) + '/revisions/' + rev),
  createSegment: (id: string, title: string, body: string) =>
    request<Mutation>('POST', '/api/segments', { id, title, body }),
  updateSegment: (id: string, expected_rev: number, title: string, body: string) =>
    request<Mutation>('PUT', '/api/segments/' + enc(id), { expected_rev, title, body }),
  archiveSegment: (id: string, expected_rev: number) =>
    request<Mutation>('POST', '/api/segments/' + enc(id) + '/archive', { expected_rev }),
  unarchiveSegment: (id: string, expected_rev: number) =>
    request<Mutation>('POST', '/api/segments/' + enc(id) + '/unarchive', { expected_rev }),
  promote: (segment: string, agent: string, doc: Doc, expected_comp_rev: number, expected_segment_rev: number) =>
    request<Mutation>('POST', '/api/segments/' + enc(segment) + '/promote', {
      agent, doc, expected_comp_rev, expected_segment_rev, segment,
    }),

  preview: (agent: string, doc: Doc, items: Item[]) =>
    request<PreviewResult>('POST', '/api/instructions/preview', { agent, doc, items }),

  composition: (agent: string, doc: Doc) => request<Composition>('GET', comp(agent, doc)),
  save: (agent: string, doc: Doc, expected_comp_rev: number, items: Item[], note: string) =>
    request<Mutation>('PUT', comp(agent, doc), { expected_comp_rev, items, note }),
  importText: (agent: string, doc: Doc, text: string) =>
    request<Mutation>('POST', comp(agent, doc) + '/import', { text }),
  setManaged: (agent: string, doc: Doc, managed: boolean, expected_comp_rev: number) =>
    request<Mutation>('POST', comp(agent, doc) + '/managed', { managed, expected_comp_rev }),
  blockToSegment: (
    agent: string,
    doc: Doc,
    expected_comp_rev: number,
    block_id: string,
    segment_id: string,
    title: string,
  ) =>
    request<Mutation>('POST', comp(agent, doc) + '/block-to-segment', {
      expected_comp_rev, block_id, segment_id, title,
    }),
  discardOverride: (agent: string, doc: Doc, expected_comp_rev: number, segment: string) =>
    request<Mutation>('POST', comp(agent, doc) + '/discard-override', { expected_comp_rev, segment }),
  revert: (agent: string, doc: Doc, expected_comp_rev: number, to_rev: number, note?: string) =>
    request<Mutation>('POST', comp(agent, doc) + '/revert', { expected_comp_rev, to_rev, note: note ?? '' }),
  revisions: (agent: string, doc: Doc, limit?: number, cursor?: string) =>
    request<Page<RevisionRow>>('GET', comp(agent, doc) + '/revisions' + page(limit, cursor)),
  renders: (agent: string, doc: Doc, limit?: number, cursor?: string) =>
    request<Page<RenderHead>>('GET', comp(agent, doc) + '/renders' + page(limit, cursor)),
  diff: (agent: string, doc: Doc, from: number, to: number) =>
    request<{ diff: Diff; from_render: RenderRow; to_render: RenderRow }>(
      'GET', comp(agent, doc) + '/diff?from=' + from + '&to=' + to),
  markReviewed: (agent: string, doc: Doc, rev: number) =>
    request<{ agent: string; doc: Doc; rev: number; reviewed: boolean }>(
      'POST', comp(agent, doc) + '/revisions/' + rev + '/review', {}),

  reviewQueue: (limit?: number, cursor?: string) =>
    request<{ revisions: ReviewEntry[]; next_cursor?: string; count: number }>(
      'GET', '/api/instructions/review' + page(limit, cursor)),
  status: (limit?: number, cursor?: string) =>
    request<Page<StatusRow>>('GET', '/api/instructions/status' + page(limit, cursor)),
  candidates: (doc: Doc, limit?: number, cursor?: string) => {
    const q = page(limit, cursor);
    return request<Page<Candidate>>(
      'GET', '/api/instructions/candidates?doc=' + enc(doc) + (q ? '&' + q.slice(1) : ''));
  },
};
