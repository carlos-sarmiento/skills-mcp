import { beforeAll, describe, expect, it, vi } from 'vitest';
import { render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { Theme } from '@astryxdesign/core/theme';
import { neutralTheme } from '@astryxdesign/theme-neutral/built';
import { Sources } from './Sources';
import { loadSession } from '../api';
import { mockFetch } from '../test/fetch';
import { sourceHref } from '../routing';
import { Agents } from './Agents';

const kit = {
  id: 'kit', kind: 'internal', url: 'git.example/kit.git', branch: 'main', subdir: '', has_token: false,
  status: 'serving', head_sha: 'abcdef1234', serving_sha: 'abcdef1234', commit_at: '2026-11-20T00:00:00Z',
  last_poll_at: '2026-11-27T00:00:00Z', poll_every_seconds: 300, skills: [], invalid_skills: [],
};

// jsdom has no modal dialog support; give it the minimum Dialog needs.
beforeAll(() => {
  const proto = HTMLDialogElement.prototype as HTMLDialogElement & Record<string, unknown>;
  proto.showModal ??= function (this: HTMLDialogElement) { this.setAttribute('open', ''); };
  proto.show ??= function (this: HTMLDialogElement) { this.setAttribute('open', ''); };
  proto.close ??= function (this: HTMLDialogElement) { this.removeAttribute('open'); };
});

describe('Sources', () => {
  it('keeps the source and its dialog when removing fails', async () => {
    mockFetch({
      'GET /api/session': () => ({ json: { subject: 's', name: 'C', csrf: 'tok' } }),
      'GET /api/sources': () => ({ json: { sources: [kit] } }),
      'DELETE /api/sources/kit': () => ({ status: 500, json: { error: { message: 'Disk is full.' } } }),
    });
    await loadSession();
    render(<Theme theme={neutralTheme} mode="light"><Sources onOpenSkill={() => undefined} /></Theme>);
    await userEvent.click(await screen.findByRole('button', { name: 'Remove' }));
    const confirm = await screen.findByRole('button', { name: 'Remove source', hidden: true });
    await userEvent.click(confirm);
    expect(await screen.findAllByText('Disk is full.')).not.toHaveLength(0);
    // The confirmation stays up and the row stays in the table.
    await waitFor(() => expect(screen.getByRole('button', { name: 'Remove source', hidden: true })).toBeEnabled());
    expect(screen.getByText('Remove kit?')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Remove' })).toBeInTheDocument();
  });

  it('opens the review for a flagged source linked from Status', async () => {
    const flagged = { ...kit, id: 'gh', kind: 'github', status: 'flagged', head_sha: '9876543210', serving_sha: '', scan: { results: [] } };
    mockFetch({
      'GET /api/session': () => ({ json: { subject: 's', name: 'C', csrf: 'tok' } }),
      'GET /api/sources': () => ({ json: { sources: [kit, flagged] } }),
    });
    await loadSession();
    window.location.hash = sourceHref('gh', true);
    render(<Theme theme={neutralTheme} mode="light"><Sources onOpenSkill={() => undefined} /></Theme>);
    expect(await screen.findByText('Review gh')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Keep blocked', hidden: true })).toBeInTheDocument();
    // Applied once: the parameters are dropped so closing does not reopen it.
    await waitFor(() => expect(window.location.hash).toBe('#/sources'));
  });

  it('opens the details of a source linked by id', async () => {
    mockFetch({
      'GET /api/session': () => ({ json: { subject: 's', name: 'C', csrf: 'tok' } }),
      'GET /api/sources': () => ({ json: { sources: [kit] } }),
    });
    await loadSession();
    window.location.hash = sourceHref('kit');
    render(<Theme theme={neutralTheme} mode="light"><Sources onOpenSkill={() => undefined} /></Theme>);
    expect(await screen.findByText('git.example/kit.git')).toBeInTheDocument();
    await waitFor(() => expect(window.location.hash).toBe('#/sources'));
  });

  it('marks the agent linked from Status', async () => {
    mockFetch({
      'GET /api/session': () => ({ json: { subject: 's', name: 'C', csrf: 'tok' } }),
      'GET /api/agents': () => ({ json: { agents: [
        { id: 'felix', assigned: ['kit/a'], served: [], last_seen_at: '2026-11-27T00:00:00Z' },
        { id: 'oli', assigned: [], served: [], last_seen_at: '2026-11-27T00:00:00Z' },
      ] } }),
    });
    await loadSession();
    window.location.hash = '#/agents?id=felix';
    const { container } = render(<Theme theme={neutralTheme} mode="light"><Agents /></Theme>);
    await waitFor(() => expect(container.querySelector('[aria-current="true"]')).toHaveTextContent('felix'));
    expect(container.querySelectorAll('[aria-current="true"]')).toHaveLength(1);
    await waitFor(() => expect(window.location.hash).toBe('#/agents'));
  });

  it('shows an add-agent failure inside the dialog and accepts server-valid IDs', async () => {
    mockFetch({
      'GET /api/session': () => ({ json: { subject: 's', name: 'C', csrf: 'tok' } }),
      'GET /api/agents': () => ({ json: { agents: [] } }),
      'POST /api/agents': () => ({ status: 409, json: { error: { message: 'That agent already exists.' } } }),
    });
    await loadSession();
    render(<Theme theme={neutralTheme} mode="light"><Agents /></Theme>);
    await userEvent.click(await screen.findByRole('button', { name: 'Add agent' }));
    const input = await screen.findByRole('textbox', { name: /Agent ID/, hidden: true });
    // The server allows capitals and colons (engine agentRe); so does the form.
    await userEvent.type(input, 'Worker:runner.01');
    const add = screen.getAllByRole('button', { name: 'Add agent', hidden: true }).at(-1)!;
    expect(add).toBeEnabled();
    await userEvent.click(add);
    // The message must be in the same dialog as the field, not only in the
    // page banner hidden behind the modal.
    const dialog = input.closest('dialog') as HTMLElement;
    expect(dialog).not.toBeNull();
    expect(await within(dialog).findByText('That agent already exists.')).toBeInTheDocument();
  });

  it('keeps checking a new source until its first check is done', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    let n = 0;
    mockFetch({
      'GET /api/session': () => ({ json: { subject: 's', name: 'C', csrf: 'tok' } }),
      'GET /api/sources': () => ({ json: { sources: [{ ...kit, status: n++ === 0 ? 'never_synced' : 'serving', serving_sha: n > 1 ? kit.serving_sha : '' }] } }),
    });
    await loadSession();
    render(<Theme theme={neutralTheme} mode="light"><Sources onOpenSkill={() => undefined} /></Theme>);
    expect(await screen.findByText('Nothing served')).toBeInTheDocument();
    await vi.advanceTimersByTimeAsync(5100);
    await waitFor(() => expect(screen.queryByText('Nothing served')).not.toBeInTheDocument());
    const before = n;
    await vi.advanceTimersByTimeAsync(15000);
    expect(n).toBe(before); // stops once nothing is waiting
    vi.useRealTimers();
  });

  it('keeps checking after a failed read while a source is waiting', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    let n = 0;
    mockFetch({
      'GET /api/session': () => ({ json: { subject: 's', name: 'C', csrf: 'tok' } }),
      'GET /api/sources': () => {
        n++;
        if (n === 2) return { status: 503, json: { error: { message: 'Busy.' } } };
        return { json: { sources: [{ ...kit, status: n >= 3 ? 'serving' : 'never_synced', serving_sha: n >= 3 ? kit.serving_sha : '' }] } };
      },
    });
    await loadSession();
    render(<Theme theme={neutralTheme} mode="light"><Sources onOpenSkill={() => undefined} /></Theme>);
    expect(await screen.findByText('Nothing served')).toBeInTheDocument();
    await vi.advanceTimersByTimeAsync(5100); // read 2 fails
    await vi.advanceTimersByTimeAsync(5100); // read 3 still happens
    await waitFor(() => expect(screen.queryByText('Nothing served')).not.toBeInTheDocument());
    expect(n).toBe(3);
    vi.useRealTimers();
  });
});
