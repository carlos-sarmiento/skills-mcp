import { describe, expect, it } from 'vitest';
import { principalLabel, relativeTime, shortSha, isNever } from './format';
import { toggled, filterSkills, sortSkills } from './screens/Assignments';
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
  it('never shows a person subject', () => {
    expect(principalLabel('agent:felix')).toBe('Agent felix');
    expect(principalLabel('human:abc-123', 'abc-123')).toBe('You');
    expect(principalLabel('human:abc-123', 'other')).toBe('A person');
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
      key: `${source}/${name}`, name, source, description, hidden: false, serving: true, status: 'serving',
    });
    const all = [s('astryx', 'kit', 'React UI'), s('wiki', 'ext', 'Knowledge')];
    expect(filterSkills(all, 'react').map((x) => x.name)).toEqual(['astryx']);
    expect(filterSkills(all, 'EXT').map((x) => x.name)).toEqual(['wiki']);
    expect(filterSkills(all, ' ')).toHaveLength(2);
  });
  it('lists servable skills first', () => {
    const mk = (key: string, serving: boolean): MatrixSkill => ({ key, name: key, source: 's', description: '', hidden: false, serving, status: serving ? 'serving' : 'flagged' });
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
    expect(routeFromHash('')).toBe('assignments');
    expect(routeFromHash('#/nope')).toBe('assignments');
  });
});
