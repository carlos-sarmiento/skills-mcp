import { describe, expect, it } from 'vitest';
import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { Theme } from '@astryxdesign/core/theme';
import { neutralTheme } from '@astryxdesign/theme-neutral/built';
import { Assignments } from './Assignments';
import { loadSession } from '../api';
import { mockFetch } from '../test/fetch';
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
    await screen.findByRole('checkbox', { name: 'Give odd to oli' });
    await userEvent.type(screen.getByRole('textbox', { name: /Find a skill/ }), 'react');
    await waitFor(() => expect(screen.queryByRole('checkbox', { name: 'Give odd to oli' })).not.toBeInTheDocument());
    expect(screen.getByRole('checkbox', { name: 'Give astryx to oli' })).toBeInTheDocument();
  });
});
