import { describe, expect, it, vi } from 'vitest';
import { render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { Theme } from '@astryxdesign/core/theme';
import { neutralTheme } from '@astryxdesign/theme-neutral/built';
import { Assignments, notServedNote } from './Assignments';
import { loadSession } from '../api';
import { mockFetch } from '../test/fetch';
import { installPowerSearchDom } from '../test/powersearch-dom';

installPowerSearchDom();
import type { Matrix } from '../api';

const matrix: Matrix = {
  agents: ['felix', 'oli'],
  skills: [
    { key: 'kit/astryx', source: 'kit', name: 'astryx', description: 'React UI', category: 'ui-design', tags: ['react'], serving: true, status: 'serving' },
    { key: 'ext/odd', source: 'ext', name: 'odd', description: 'Flagged one', category: '', tags: [], serving: false, status: 'flagged' },
  ],
  cells: { felix: ['kit/astryx'], oli: [] },
};

function renderIt() {
  return render(
    <Theme theme={neutralTheme} mode="light">
      <Assignments onOpenSkill={() => undefined} />
    </Theme>,
  );
}

describe('Assignments', () => {
  it('shows the matrix and assigns a skill when a box is ticked', async () => {
    let current: Matrix = structuredClone(matrix);
    const calls = mockFetch({
      'GET /api/session': () => ({ json: { subject: 's', name: 'C', csrf: 'tok' } }),
      'GET /api/matrix': () => ({ json: current }),
      'POST /api/agents/oli/assign': (b) => {
        current = { ...current, cells: { ...current.cells, oli: (b as { skills: string[] }).skills } };
        return { status: 204 };
      },
    });
    await loadSession();
    renderIt();
    const box = await screen.findByRole('checkbox', { name: 'Give astryx to oli' });
    expect(box).not.toBeChecked();
    expect(screen.getByRole('checkbox', { name: 'Give astryx to felix' })).toBeChecked();
    expect(screen.getByText('Flagged')).toBeInTheDocument();

    await userEvent.click(box);
    await waitFor(() => expect(calls.some((c) => c.method === 'POST' && c.url === '/api/agents/oli/assign')).toBe(true));
    const post = calls.find((c) => c.method === 'POST')!;
    expect(post.body).toEqual({ skills: ['kit/astryx'] });
    await waitFor(() => expect(screen.getByRole('checkbox', { name: 'Give astryx to oli' })).toBeChecked());
  });

  it('shows the server error and reloads the real state when a change fails', async () => {
    mockFetch({
      'GET /api/session': () => ({ json: { subject: 's', name: 'C', csrf: 'tok' } }),
      'GET /api/matrix': () => ({ json: matrix }),
      'POST /api/agents/oli/assign': () => ({ status: 400, json: { error: { code: 'invalid', message: 'unknown skill' } } }),
    });
    await loadSession();
    renderIt();
    await userEvent.click(await screen.findByRole('checkbox', { name: 'Give astryx to oli' }));
    expect(await screen.findByText('unknown skill')).toBeInTheDocument();
    await waitFor(() => expect(screen.getByRole('checkbox', { name: 'Give astryx to oli' })).not.toBeChecked());
  });

  it('filters skills by search', async () => {
    mockFetch({
      'GET /api/matrix': () => ({ json: matrix }),
    });
    renderIt();
    await screen.findByRole('checkbox', { name: 'Give odd to oli once ext is served' });
    const user = userEvent.setup();
    await user.type(screen.getByRole('combobox', { name: 'Find skills' }), 'react');
    await user.keyboard('{Enter}');
    await waitFor(() => expect(screen.queryByRole('checkbox', { name: 'Give odd to oli once ext is served' })).not.toBeInTheDocument());
    expect(screen.getByRole('checkbox', { name: 'Give astryx to oli' })).toBeInTheDocument();
  });

  it('filters by source status from the PowerSearch bar', async () => {
    mockFetch({ 'GET /api/matrix': () => ({ json: matrix }) });
    renderIt();
    await screen.findByRole('checkbox', { name: 'Give astryx to oli' });
    const user = userEvent.setup();
    await user.type(screen.getByRole('combobox', { name: 'Find skills' }), 'source status flagged');
    await user.click(await screen.findByRole('option', { name: /^Source status is Flagged/, hidden: true }));
    await waitFor(() => expect(screen.queryByRole('checkbox', { name: 'Give astryx to oli' })).not.toBeInTheDocument());
    expect(screen.getByRole('checkbox', { name: 'Give odd to oli once ext is served' })).toBeInTheDocument();
    expect(screen.getByText('1 of 2 skills')).toBeInTheDocument();
  });

  it('shows a card with labelled boxes per skill on a phone', async () => {
    vi.spyOn(window, 'matchMedia').mockImplementation((q: string) => ({
      matches: true, media: q, onchange: null,
      addListener: () => undefined, removeListener: () => undefined,
      addEventListener: () => undefined, removeEventListener: () => undefined, dispatchEvent: () => false,
    }) as unknown as MediaQueryList);
    let current: Matrix = structuredClone(matrix);
    const calls = mockFetch({
      'GET /api/session': () => ({ json: { subject: 's', name: 'C', csrf: 'tok' } }),
      'GET /api/matrix': () => ({ json: current }),
      'POST /api/agents/oli/assign': (b) => {
        current = { ...current, cells: { ...current.cells, oli: (b as { skills: string[] }).skills } };
        return { status: 204 };
      },
    });
    await loadSession();
    renderIt();
    const list = await screen.findByRole('list', { name: 'Skills' });
    expect(screen.queryByRole('table')).not.toBeInTheDocument();
    const cards = within(list).getAllByRole('listitem');
    expect(cards).toHaveLength(2);
    // Each agent is a visible, labelled box on the card.
    expect(within(cards[0]).getByRole('checkbox', { name: 'felix' })).toBeChecked();
    await userEvent.click(within(cards[0]).getByRole('checkbox', { name: 'oli' }));
    await waitFor(() => expect(calls.some((c) => c.method === 'POST' && c.url.endsWith('/api/agents/oli/assign'))).toBe(true));
    // A blocked source says the box only takes effect after approval.
    expect(within(cards[1]).getByText(/ext is flagged.*once its commit is approved/)).toBeInTheDocument();
  });

  it('explains a skill that is not served by its source status', () => {
    expect(notServedNote({ source: 'gh', status: 'flagged' })).toMatch(/flagged.*approved/);
    expect(notServedNote({ source: 'gh', status: 'scan_failed' })).toMatch(/scan of gh failed.*rescan passes/);
    // Only a flagged commit can be approved (engine.ApproveCommit).
    expect(notServedNote({ source: 'gh', status: 'scan_failed' })).not.toMatch(/approv/);
    // A source that is still syncing or scanning is not "blocked" and needs no approval.
    expect(notServedNote({ source: 'gh', status: 'scan_pending' })).not.toMatch(/approv|blocked/);
    expect(notServedNote({ source: 'new', status: 'never_synced' })).not.toMatch(/approv|blocked/);
  });
});
