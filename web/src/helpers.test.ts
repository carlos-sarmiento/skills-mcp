import { describe, expect, it } from 'vitest';
import { principalLabel, relativeTime, shortSha, isNever, orderAgents, pillColor, prettyLabel, splitAgent } from './format';
import { attention } from './screens/Dashboard';
import type { Agent, Source } from './api';
import { toggled, sortSkills } from './screens/Assignments';
import { matchSkill } from './skillSearch';
import type { PowerSearchFilter } from '@astryxdesign/core/PowerSearch';
import { buildInput } from './screens/SourceForm';
import { detailText } from './screens/Activity';
import { stripFrontMatter } from './components/SkillReader';
import { routeFromHash } from './App';
import type { Matrix, MatrixSkill } from './api';

describe('format', () => {
  it('treats the zero time as never', () => {
    expect(isNever('0001-01-01T00:00:00Z')).toBe(true);
    expect(relativeTime('0001-01-01T00:00:00Z')).toBe('never');
  });
  it('formats relative times', () => {
    const now = new Date('2026-11-18T08:00:00Z');
    expect(relativeTime('2026-11-18T07:59:50Z', now)).toBe('just now');
    expect(relativeTime('2026-11-18T07:30:00Z', now)).toBe('30 min ago');
    expect(relativeTime('2026-11-18T05:00:00Z', now)).toBe('3 h ago');
  });
  it('identifies the current person and distinguishes other audit subjects', () => {
    expect(principalLabel('agent:felix')).toBe('Agent felix');
    expect(principalLabel('human:abc-123', 'abc-123')).toBe('You');
    expect(principalLabel('human:abc-123', 'other')).toBe('abc-123');
    expect(principalLabel('abc-123', 'abc-123')).toBe('You');
    // Other people show by their last known name, else their subject.
    expect(principalLabel('human:other', 'abc-123', { 'human:other': 'Ana' })).toBe('Ana');
    expect(principalLabel('human:abc-123', 'abc-123', { 'human:abc-123': 'Carlos' })).toBe('You');
    expect(principalLabel('human:nobody', 'abc-123', {})).toBe('nobody');
    expect(shortSha('')).toBe('—');
  });
});

describe('assignments helpers', () => {
  const m: Matrix = { agents: ['felix'], skills: [], cells: { felix: ['kit/a'] } };
  it('toggles one cell without touching the input', () => {
    expect(toggled(m, 'felix', 'kit/b', true).cells.felix.sort()).toEqual(['kit/a', 'kit/b']);
    expect(toggled(m, 'felix', 'kit/a', false).cells.felix).toEqual([]);
    expect(toggled(m, 'oli', 'kit/a', true).cells.oli).toEqual(['kit/a']);
    expect(m.cells.felix).toEqual(['kit/a']);
  });
  it('filters by name, source or description', () => {
    const s = (name: string, source: string, description: string): MatrixSkill => ({
      key: `${source}/${name}`, name, source, description, category: '', tags: [], serving: true, status: 'serving',
    });
    const all = [s('astryx', 'kit', 'React UI'), s('wiki', 'ext', 'Knowledge')];
    const mx: Matrix = { agents: [], skills: all, cells: {} };
    const find = (q: string) => all.filter((x) => matchSkill(x, mx, [text(q)])).map((x) => x.name);
    expect(find('react')).toEqual(['astryx']);
    expect(find('EXT')).toEqual(['wiki']);
    expect(find(' ')).toHaveLength(2);
  });
  it('lists servable skills first', () => {
    const mk = (key: string, serving: boolean): MatrixSkill => ({ key, name: key, source: 's', description: '', category: '', tags: [], serving, status: serving ? 'serving' : 'flagged' });
    expect(sortSkills([mk('a', false), mk('c', true), mk('b', true)]).map((x) => x.key)).toEqual(['b', 'c', 'a']);
  });
});

describe('source form', () => {
  const base = { id: 'kit', kind: 'github' as const, url: ' https://github.com/a/b.git ', branch: '', subdir: '', token: '', removeToken: false };
  it('sends kind only when adding and defaults the branch', () => {
    expect(buildInput(base, false)).toEqual({ id: 'kit', kind: 'github', url: 'https://github.com/a/b.git', branch: 'main' });
    expect(buildInput(base, true)).toEqual({ id: 'kit', url: 'https://github.com/a/b.git', branch: 'main' });
  });
  it('keeps, replaces or removes the token', () => {
    expect(buildInput(base, true).token).toBeUndefined();
    expect(buildInput({ ...base, token: 'secret' }, true).token).toBe('secret');
    expect(buildInput({ ...base, token: 'secret', removeToken: true }, true).token).toBe('');
  });
});

describe('misc', () => {
  it('renders activity detail', () => {
    expect(detailText('{"agent":"oli","skills":["kit/a","kit/b"]}')).toBe('agent: oli · skills: kit/a, kit/b');
    expect(detailText('not json')).toBe('not json');
  });
  it('strips SKILL.md front matter', () => {
    expect(stripFrontMatter('---\nname: a\n---\n# Body\n')).toBe('# Body\n');
    expect(stripFrontMatter('# No header')).toBe('# No header');
  });
  it('routes from the hash', () => {
    expect(routeFromHash('#/sources')).toBe('sources');
    expect(routeFromHash('')).toBe('status');
    expect(routeFromHash('#/nope')).toBe('status');
  });
});
describe('profiles and pills', () => {
  it('orders each agent before its profiles', () => {
    expect(orderAgents(['oli', 'adrianne@doc-review', 'felix', 'adrianne', 'adrianne@a'])).toEqual(['adrianne', 'adrianne@a', 'adrianne@doc-review', 'felix', 'oli']);
    expect(splitAgent('adrianne@doc-review')).toEqual({ agent: 'adrianne', profile: 'doc-review' });
    expect(splitAgent('felix')).toEqual({ agent: 'felix', profile: '' });
  });
  it('gives a value the same pill color every time', () => {
    expect(pillColor('Docs')).toBe(pillColor('docs'));
    expect(prettyLabel('development-delivery')).toBe('Development delivery');
  });
  it('filters by category and tag', () => {
    const sk = (name: string, category: string, tags: string[]): MatrixSkill => ({ key: 'k/' + name, name, source: 'k', description: '', category, tags, serving: true, status: 'serving' });
    const all = [sk('a', 'research', []), sk('b', '', ['office'])];
    const mx: Matrix = { agents: [], skills: all, cells: {} };
    const find = (fs: PowerSearchFilter[]) => all.filter((x) => matchSkill(x, mx, fs)).map((x) => x.name);
    expect(find([text('resea')])).toEqual(['a']);
    expect(find([text('office')])).toEqual(['b']);
    expect(find([set('category', 'is', 'research')])).toEqual(['a']);
    expect(find([set('tag', 'is', 'OFFICE')])).toEqual(['b']);
    expect(find([set('category', 'not', 'research')])).toEqual(['b']);
  });
  it('combines filters, including who has the skill and source status', () => {
    const sk = (name: string, source: string, serving: boolean): MatrixSkill => ({ key: source + '/' + name, name, source, description: '', category: '', tags: [], serving, status: serving ? 'serving' : 'flagged' });
    const all = [sk('a', 'kit', true), sk('b', 'kit', true), sk('c', 'ext', false)];
    const mx: Matrix = { agents: ['felix', 'oli'], skills: all, cells: { felix: ['kit/a', 'ext/c'], oli: ['kit/b'] } };
    const find = (fs: PowerSearchFilter[]) => all.filter((x) => matchSkill(x, mx, fs)).map((x) => x.name);
    // Tokens AND together: kit skills that felix does not have.
    expect(find([set('source', 'is', 'kit'), set('agent', 'not', 'felix')])).toEqual(['b']);
    expect(find([set('agent', 'in', 'felix', 'oli')])).toEqual(['a', 'b', 'c']);
    expect(find([set('agent', 'out', 'felix', 'oli')])).toEqual([]);
    expect(find([set('status', 'is', 'flagged')])).toEqual(['c']);
    expect(find([set('status', 'out', 'flagged'), text('a')])).toEqual(['a']);
  });
});

function text(v: string): PowerSearchFilter {
  return { field: 'q', operator: 'contains', value: { type: 'string', value: v } };
}
function set(field: string, operator: 'is' | 'not' | 'in' | 'out', ...vs: string[]): PowerSearchFilter {
  return operator === 'is' || operator === 'not'
    ? { field, operator, value: { type: 'enum', value: vs[0] } }
    : { field, operator, value: { type: 'enum_list', value: vs } };
}

describe('status page', () => {
  const now = new Date('2026-11-19T18:00:00Z');
  const src = (over: Partial<Source>): Source => ({
    id: 'kit', kind: 'internal', url: 'u', branch: 'main', subdir: '', has_token: false, status: 'serving', head_sha: 'a', serving_sha: 'a',
    scan_state: 'not_needed', last_poll_at: '2026-11-19T17:58:00Z', last_sync_at: '2026-11-19T10:00:00Z', commit_at: '2026-11-18T10:00:00Z',
    poll_every_seconds: 300, last_error: '', skills: [], ...over,
  });
  const agent = (over: Partial<Agent>): Agent => ({ id: 'felix', first_seen_at: '', last_seen_at: '2026-11-19T17:00:00Z', assigned: ['kit/a'], served: ['kit/a'], ...over });
  it('is clear when everything is serving', () => {
    expect(attention([src({})], [agent({})], now)).toEqual([]);
  });
  it('lists problems, blocking ones first', () => {
    const got = attention(
      [src({ id: 'late', last_poll_at: '2026-11-19T16:00:00Z' }), src({ id: 'gh', kind: 'github', status: 'flagged', serving_sha: '' })],
      [agent({ id: 'oli', served: [] }), agent({ id: 'viola', last_seen_at: '2026-11-10T00:00:00Z' }), agent({ id: 'viola@x', last_seen_at: '' })],
      now,
    );
    expect(got.map((i) => i.id)).toEqual(['src-flag-gh', 'src-late-late', 'agent-short-oli', 'agent-quiet-viola']);
  });
  it('counts an agent as connected when any of its profiles connected', () => {
    const got = attention(
      [],
      [
        agent({ id: 'adrianne', last_seen_at: '2026-11-10T00:00:00Z' }),
        agent({ id: 'adrianne@doc-review', last_seen_at: '2026-11-19T16:00:00Z' }),
        agent({ id: 'adrianne@twitter', last_seen_at: '2026-11-01T00:00:00Z' }),
      ],
      now,
    );
    expect(got).toEqual([]);
  });
  it('flags an agent only when it and all its profiles are quiet, using the latest connection', () => {
    const got = attention(
      [],
      [agent({ id: 'viola', last_seen_at: '' }), agent({ id: 'viola@x', last_seen_at: '2026-11-12T00:00:00Z' })],
      now,
    );
    expect(got.map((i) => i.id)).toEqual(['agent-quiet-viola']);
    expect(got[0].title).toBe('viola has not connected for ' + relativeTime('2026-11-12T00:00:00Z', now).replace(' ago', ''));
  });
});
