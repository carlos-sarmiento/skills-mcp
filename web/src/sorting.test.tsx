import { describe, expect, it } from 'vitest';
import { render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { Theme } from '@astryxdesign/core/theme';
import { neutralTheme } from '@astryxdesign/theme-neutral/built';
import { Sources, sourceComparators } from './screens/Sources';
import { Agents, agentComparators } from './screens/Agents';
import { Assignments, skillComparators } from './screens/Assignments';
import { byTime, liveSort } from './sorting';
import { loadSession, type Matrix } from './api';
import { mockFetch } from './test/fetch';

const src = (id: string, over: Record<string, unknown> = {}) => ({
  id, kind: 'internal', url: 'git.example/' + id + '.git', branch: 'main', subdir: '', has_token: false,
  status: 'serving', head_sha: 'abcdef1234', serving_sha: 'abcdef1234', commit_at: '2026-11-20T00:00:00Z',
  last_poll_at: '2026-11-27T00:00:00Z', poll_every_seconds: 300, skills: [], invalid_skills: [], ...over,
});

// rowOrder reads the first cell of every body row, in order.
function rowOrder(names: string[]): string[] {
  const table = screen.getByRole('table');
  return within(table)
    .getAllByRole('row')
    .slice(1)
    .map((r) => {
      const text = within(r).getAllByRole('cell')[0].textContent ?? '';
      return names.find((n) => text.startsWith(n + 'git.example/')) ?? text;
    });
}

describe('every table is sortable', () => {
  it('makes every data column sortable and leaves Actions alone', () => {
    expect(Object.keys(sourceComparators).sort()).toEqual(['commit_at', 'id', 'kind', 'last_poll_at', 'skills', 'status']);
    expect(Object.keys(agentComparators).sort()).toEqual(['assigned', 'id', 'last_seen_at', 'served']);
    const m: Matrix = { agents: ['felix', 'adrianne@doc-review'], skills: [], cells: {} };
    expect(Object.keys(skillComparators(m)).sort()).toEqual(['agent:adrianne@doc-review', 'agent:felix', 'category', 'name', 'source', 'tags']);
  });

  it('drops a sort on a column that no longer exists', () => {
    const before: Matrix = { agents: ['felix', 'oli'], skills: [], cells: {} };
    const after: Matrix = { agents: ['felix'], skills: [], cells: {} };
    const sort = [{ sortKey: 'agent:oli', direction: 'descending' as const }];
    expect(liveSort(sort, skillComparators(before))).toBe(sort);
    expect(liveSort(sort, skillComparators(after))).toEqual([]);
  });

  it('resets the phone Sort by choice when its agent is removed', async () => {
    const skill = (key: string) => ({ key, source: 'kit', name: key, description: '', category: '', tags: null, serving: true, status: 'serving' });
    let agents = ['felix', 'oli'];
    mockFetch({
      'GET /api/session': () => ({ json: { subject: 's', name: 'C', csrf: 'tok' } }),
      'GET /api/matrix': () => ({ json: { agents, skills: [skill('kit/a'), skill('kit/b')], cells: { oli: ['kit/b'] } } }),
      'POST /api/agents/felix/assign': () => ({ status: 204 }),
    });
    const mm = window.matchMedia;
    window.matchMedia = ((q: string) => ({ matches: q.includes('max-width'), media: q, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {} })) as never;
    try {
      await loadSession();
      window.location.hash = '#/assignments';
      render(<Theme theme={neutralTheme} mode="light"><Assignments onOpenSkill={() => undefined} /></Theme>);
      await screen.findByText('kit/a');
      await userEvent.click(await screen.findByRole('combobox', { name: 'Sort by' }));
      await userEvent.click(await screen.findByRole('option', { name: 'Ticked for oli' }));
      expect(screen.getByRole('combobox', { name: 'Sort by' })).toHaveTextContent('Ticked for oli');
      agents = ['felix'];
      // Ticking a box reloads the matrix; any change that reloads it works.
      await userEvent.click(screen.getAllByRole('checkbox', { name: 'felix' })[0]);
      await waitFor(() => expect(screen.getByRole('combobox', { name: 'Sort by' })).toHaveTextContent('Default order'));
      expect(screen.queryByRole('checkbox', { name: 'oli' })).toBeNull();
    } finally {
      window.matchMedia = mm;
    }
  });

  it('sorts missing times as the oldest', () => {
    const cmp = byTime<{ t: string }>((r) => r.t);
    const rows = [{ t: '2026-11-20T00:00:00Z' }, { t: '' }, { t: '0001-01-01T00:00:00Z' }, { t: '2026-11-01T00:00:00Z' }];
    expect([...rows].sort(cmp).map((r) => r.t)).toEqual(['', '0001-01-01T00:00:00Z', '2026-11-01T00:00:00Z', '2026-11-20T00:00:00Z']);
  });

  it('sorts an agent column by ticked skills', () => {
    const m: Matrix = { agents: ['felix'], skills: [], cells: { felix: ['kit/b'] } };
    const cmp = skillComparators(m)['agent:felix'];
    const rows = [{ key: 'kit/a' }, { key: 'kit/b' }] as never[];
    expect([...rows].sort((a, b) => -cmp(a, b)).map((r: { key: string }) => r.key)).toEqual(['kit/b', 'kit/a']);
  });

  it('reorders the Sources table when a header is clicked', async () => {
    mockFetch({
      'GET /api/session': () => ({ json: { subject: 's', name: 'C', csrf: 'tok' } }),
      'GET /api/sources': () => ({ json: { sources: [src('beta', { skills: [{}, {}] }), src('alpha'), src('gamma', { skills: [{}] })] } }),
    });
    await loadSession();
    window.location.hash = '#/sources';
    render(<Theme theme={neutralTheme} mode="light"><Sources onOpenSkill={() => undefined} /></Theme>);
    await screen.findByText('alpha');
    const names = ['alpha', 'beta', 'gamma'];
    expect(rowOrder(names)).toEqual(['beta', 'alpha', 'gamma']);
    const header = within(screen.getByRole('table')).getByRole('button', { name: /Source/ });
    await userEvent.click(header);
    expect(rowOrder(names)).toEqual(['alpha', 'beta', 'gamma']);
    await userEvent.click(header);
    expect(rowOrder(names)).toEqual(['gamma', 'beta', 'alpha']);
    await userEvent.click(within(screen.getByRole('table')).getByRole('button', { name: /Skills/ }));
    expect(rowOrder(names)).toEqual(['alpha', 'gamma', 'beta']);
  });

  it('gives Agents and Assignments sortable headers', async () => {
    mockFetch({
      'GET /api/session': () => ({ json: { subject: 's', name: 'C', csrf: 'tok' } }),
      'GET /api/agents': () => ({ json: { agents: [{ id: 'felix', assigned: [], served: [], last_seen_at: '' }] } }),
      'GET /api/matrix': () => ({ json: { agents: ['felix'], skills: [{ key: 'kit/a', source: 'kit', name: 'a', description: '', category: '', tags: null, serving: true, status: 'serving' }], cells: {} } }),
    });
    await loadSession();
    window.location.hash = '#/agents';
    const a = render(<Theme theme={neutralTheme} mode="light"><Agents /></Theme>);
    await screen.findByText('felix');
    for (const name of ['Agent', 'Assigned', 'Served now', 'Last connected']) {
      expect(within(screen.getByRole('table')).getByRole('button', { name: new RegExp(name) })).toBeInTheDocument();
    }
    a.unmount();
    window.location.hash = '#/assignments';
    render(<Theme theme={neutralTheme} mode="light"><Assignments onOpenSkill={() => undefined} /></Theme>);
    await screen.findByRole('table');
    for (const name of ['Skill', 'Source']) {
      expect(within(screen.getByRole('table')).getByRole('button', { name: new RegExp('^' + name) })).toBeInTheDocument();
    }
  });
});
