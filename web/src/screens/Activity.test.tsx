import { describe, expect, it } from 'vitest';
import { render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { Theme } from '@astryxdesign/core/theme';
import { neutralTheme } from '@astryxdesign/theme-neutral/built';
import { Activity } from './Activity';
import { mockFetch } from '../test/fetch';
import { installPowerSearchDom } from '../test/powersearch-dom';
import { activityQuery } from '../activitySearch';

installPowerSearchDom();
import type { Activity as Entry } from '../api';

const rec = (id: number, action = 'assign', detail = '{"agent":"oli","skills":["kit/a"]}'): Entry => ({
  id, at: '2026-11-27T20:00:00Z', principal: 'agent:felix', action, detail,
});

function renderIt() {
  return render(<Theme theme={neutralTheme} mode="light"><Activity selfSubject="carlos" /></Theme>);
}

describe('Activity', () => {
  it('pages to older changes with the cursor the server returned', async () => {
    const calls = mockFetch({
      'GET /api/activity': () => ({ json: {} }),
    });
    // Route by query string: first page, then the page before id 3.
    const fetchFn = globalThis.fetch as unknown as { mockImplementation: (f: (u: string) => Promise<Response>) => void };
    fetchFn.mockImplementation(async (u: string) => {
      calls.push({ method: 'GET', url: String(u), headers: {}, body: undefined });
      const before = new URL(String(u), 'http://x').searchParams.get('before');
      const body = before === '3' ? { activity: [rec(2), rec(1)] } : { activity: [rec(5), rec(4), rec(3)], next_before: 3 };
      return new Response(JSON.stringify(body), { status: 200, headers: { 'Content-Type': 'application/json' } });
    });
    renderIt();
    const list = await screen.findByRole('list', { name: 'Changes' });
    expect(within(list).getAllByRole('listitem')).toHaveLength(3);
    expect(screen.getByText('Showing the latest 3 changes.')).toBeInTheDocument();
    await userEvent.click(screen.getByRole('button', { name: 'Show older' }));
    await waitFor(() => expect(within(list).getAllByRole('listitem')).toHaveLength(5));
    expect(calls.some((c) => c.url.includes('before=3'))).toBe(true);
    // The end of the log: no cursor, so no button.
    expect(screen.queryByRole('button', { name: 'Show older' })).not.toBeInTheDocument();
    expect(screen.getByText('5 changes, all shown.')).toBeInTheDocument();
  });

  it('shows other people by name, keeping names from earlier pages', async () => {
    mockFetch({});
    const fetchFn = globalThis.fetch as unknown as { mockImplementation: (f: (u: string) => Promise<Response>) => void };
    const by = (id: number, principal: string): Entry => ({ ...rec(id), principal });
    fetchFn.mockImplementation(async (u: string) => {
      const before = new URL(String(u), 'http://x').searchParams.get('before');
      const body = before === '2'
        ? { activity: [by(1, 'human:ana-sub')], names: {} }
        : { activity: [by(3, 'human:ana-sub'), by(2, 'human:carlos')], next_before: 2, names: { 'human:ana-sub': 'Ana', 'human:carlos': 'Carlos' } };
      return new Response(JSON.stringify(body), { status: 200, headers: { 'Content-Type': 'application/json' } });
    });
    renderIt();
    const list = await screen.findByRole('list', { name: 'Changes' });
    expect(within(list).getByText(/^Ana ·/)).toBeInTheDocument();
    expect(within(list).getByText(/^You ·/)).toBeInTheDocument();
    expect(within(list).queryByText(/ana-sub/)).not.toBeInTheDocument();
    await userEvent.click(screen.getByRole('button', { name: 'Show older' }));
    await waitFor(() => expect(within(list).getAllByText(/^Ana ·/)).toHaveLength(2));
  });

  it('searches and filters on the server through PowerSearch', async () => {
    const urls: string[] = [];
    mockFetch({});
    const fetchFn = globalThis.fetch as unknown as { mockImplementation: (f: (u: string) => Promise<Response>) => void };
    fetchFn.mockImplementation(async (u: string) => {
      urls.push(String(u));
      const p = new URL(String(u), 'http://x').searchParams;
      const body = p.get('action') === 'sync' ? { activity: [rec(9, 'sync', '{"source":"kit"}')] } : { activity: [rec(10), rec(9, 'sync', '{"source":"kit"}')] };
      return new Response(JSON.stringify(body), { status: 200, headers: { 'Content-Type': 'application/json' } });
    });
    const user = userEvent.setup();
    renderIt();
    const list = await screen.findByRole('list', { name: 'Changes' });
    expect(within(list).getAllByRole('listitem')).toHaveLength(2);
    await user.type(screen.getByRole('combobox', { name: 'Search and filter activity' }), 'action new commit');
    await user.click(await screen.findByRole('option', { name: /Action is New commit/, hidden: true }));
    await waitFor(() => expect(within(screen.getByRole('list', { name: 'Changes' })).getAllByRole('listitem')).toHaveLength(1));
    expect(urls.at(-1)).toContain('action=sync');
    expect(screen.getByRole('button', { name: /Remove Action: is New commit/ })).toBeInTheDocument();
  });

  it('sends the Who filter to the server', async () => {
    const urls: string[] = [];
    mockFetch({});
    const fetchFn = globalThis.fetch as unknown as { mockImplementation: (f: (u: string) => Promise<Response>) => void };
    fetchFn.mockImplementation(async (u: string) => {
      urls.push(String(u));
      const who = new URL(String(u), 'http://x').searchParams.get('principal');
      const body = who === 'system' ? { activity: [{ ...rec(7, 'sync', '{"source":"kit"}'), principal: 'system' }] } : { activity: [rec(8), { ...rec(7, 'sync', '{"source":"kit"}'), principal: 'system' }] };
      return new Response(JSON.stringify(body), { status: 200, headers: { 'Content-Type': 'application/json' } });
    });
    const user = userEvent.setup();
    renderIt();
    const list = await screen.findByRole('list', { name: 'Changes' });
    expect(within(list).getAllByRole('listitem')).toHaveLength(2);
    await user.type(screen.getByRole('combobox', { name: 'Search and filter activity' }), 'who system');
    await user.click(await screen.findByRole('option', { name: /^Who is "?system"?/, hidden: true }));
    await waitFor(() => expect(urls.at(-1)).toContain('principal=system'));
    await waitFor(() => expect(within(screen.getByRole('list', { name: 'Changes' })).getAllByRole('listitem')).toHaveLength(1));
  });

  it('maps filters to one value per server parameter', () => {
    const f = (field: string, value: string) => ({ field, operator: field === 'q' ? 'contains' : 'is', value: { type: field === 'action' ? 'enum' : 'string', value } }) as never;
    expect(activityQuery([])).toEqual({ query: {}, ignored: 0 });
    expect(activityQuery([f('q', ' kit '), f('action', 'sync'), f('principal', 'agent:felix')])).toEqual({
      query: { text: 'kit', action: 'sync', principal: 'agent:felix' }, ignored: 0,
    });
    // The server takes one action; the newest token wins and the other is reported.
    expect(activityQuery([f('action', 'sync'), f('action', 'scan')])).toEqual({ query: { action: 'scan' }, ignored: 1 });
  });
});
