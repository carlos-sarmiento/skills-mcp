import { mockFetch } from '../../test/fetch';
import type { Composition, InstructionConfig, SegmentRow, StatusRow } from '../../instructionsApi';

export const config: InstructionConfig = {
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

export const composition = (over: Partial<Composition> = {}): Composition => ({
  agent: 'felix',
  doc: 'agents',
  managed: true,
  comp_rev: 3,
  items: [
    { kind: 'segment', segment: 'red-lines', title: 'Red lines', shared_rev: 4, shared_body: 'shared text' },
    { kind: 'override', segment: 'own-rule', body: 'my own text', fork_rev: 2, title: 'Own rule', shared_rev: 5, shared_body: 'the shared version', drift: 3 },
    { kind: 'block', id: '0190aa00-0000-7000-8000-000000000001', title: 'Ship notes', body: 'Cite the file and line.' },
  ],
  unit: 'utf8_bytes',
  limit: 32768,
  warn: 24576,
  render: { seq: 9, comp_rev: 3, cause: 'composition', cause_ref: 'felix/agents@3', size: 1200, digest: 'abc', created_at: '2026-12-01T20:00:00Z', text: '# rendered' },
  last_read_seq: 9,
  last_read_at: '2026-12-01T20:00:00Z',
  ...over,
});

export const segmentRow = (over: Partial<SegmentRow> = {}): SegmentRow => ({
  id: 'red-lines', title: 'Red lines', rev: 4, archived: false, global: false, references: 2, overrides: 1, size: 640,
  created_at: '2026-12-01T20:00:00Z', ...over,
});

export function routes(over: Record<string, (b: unknown) => { status?: number; json?: unknown }> = {}) {
  const base: Record<string, (b: unknown) => { status?: number; json?: unknown }> = {
    'GET /api/session': () => ({ json: { subject: 'carlos', name: 'Carlos', csrf: 'tok' } }),
    'GET /api/instructions/config': () => ({ json: config }),
    'GET /api/agents': () => ({ json: { agents: [{ id: 'felix', first_seen_at: '', last_seen_at: '', assigned: [], served: [] }, { id: 'oli', first_seen_at: '', last_seen_at: '', assigned: [], served: [] }] } }),
    'GET /api/compositions/felix/agents': () => ({ json: composition() }),
    'POST /api/instructions/preview': () => ({ json: { text: '# rendered', digest: 'abc', size: 1200, unit: 'utf8_bytes', limit: 32768, warn: 24576, seq: 9, changed: false, errors: [] } }),
    'GET /api/segments': () => ({ json: { items: [segmentRow(), segmentRow({ id: 'own-rule', title: 'Own rule', rev: 5, references: 0, overrides: 2 })] } }),
    'GET /api/instructions/review': () => ({ json: { revisions: [], count: 0 } }),
    'GET /api/instructions/status': () => ({ json: { items: [] } }),
  };
  return mockFetch({ ...base, ...over });
}




export const statusRow = (over: Partial<StatusRow> = {}): StatusRow => ({
  agent: 'felix', doc: 'agents', managed: true, comp_rev: 3, seq: 9, digest: 'abc',
  size: 1200, unit: 'utf8_bytes', limit: 32768, warn: 24576,
  read_seq: 9, read_at: '2026-12-01T20:00:00Z', render_at: '2026-12-01T20:00:00Z',
  stale: false, unreviewed: 0, ...over,
});
