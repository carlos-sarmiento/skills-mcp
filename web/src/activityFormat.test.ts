import { describe, expect, it } from 'vitest';
import { eventSummary } from './activityFormat';

describe('eventSummary', () => {
  it('reads like a sentence for each audit action', () => {
    expect(eventSummary({ action: 'assign', detail: '{"agent":"felix","skills":["kit/a","kit/b"]}' })).toBe('Assigned 2 skills to felix');
    expect(eventSummary({ action: 'assign', detail: '{"agent":"felix","skills":["kit/a"]}' })).toBe('Assigned kit/a to felix');
    expect(eventSummary({ action: 'sync', detail: '{"source":"kit","commit":"headsha123"}' })).toBe('New commit headsha on kit');
    expect(eventSummary({ action: 'read skill', detail: '{"skill":"kit/memory","path":"SKILL.md"}' })).toBe('Read SKILL.md of kit/memory');
    expect(eventSummary({ action: 'import_kit_packages', detail: '{"source":"kit","agents":3}' })).toBe('Imported kit packages for 3 agents');
    expect(eventSummary({ action: 'refresh_all', detail: '{"sources":1}' })).toBe('Checked all 1 source');
    expect(eventSummary({ action: 'add_source', detail: '{"id":"kit"}' })).toBe('Added source kit');
  });
  it('falls back to readable words for unknown actions and bad detail', () => {
    expect(eventSummary({ action: 'prune_cache_entries', detail: 'not json' })).toBe('Prune cache entries');
    // A known action with unreadable detail still gets its sentence.
    expect(eventSummary({ action: 'import_kit_packages', detail: 'not json' })).toBe('Imported kit packages');
  });
});
