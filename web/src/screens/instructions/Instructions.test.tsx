// The instruction screens' behavior, from the browser's side: limits come only
// from the server's config, a save needs a note, a stale save offers Reload
// rather than guessing, and the review queue's Revert speaks the heads the
// server expects (D18).
import { beforeEach, describe, expect, it } from 'vitest';
import { render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { Theme } from '@astryxdesign/core/theme';
import { neutralTheme } from '@astryxdesign/theme-neutral/built';
import { Instructions } from './Instructions';
import { keyOf, moveItem, newBlockId, draftOf } from './AgentsEditor';
import { segmentIdOk, usageLine } from './Segments';
import { ConflictError, ApiError, isConflict, loadSession } from '../../api';
import { config, composition, routes, segmentRow, statusRow } from './testFixtures';
import type { Item, ReviewEntry } from '../../instructionsApi';

function renderIt(cfg = config) {
  return render(
    <Theme theme={neutralTheme} mode="light">
      <Instructions config={cfg} error={null} retry={() => undefined} />
    </Theme>,
  );
}

// openEditor waits for the editor to finish its first read. Everything else in
// these tests acts on a screen that has already loaded its composition, so a
// test never races the load.
async function openEditor(cfg = config) {
  renderIt(cfg);
  await screen.findByRole('heading', { name: 'Composed files' });
  return screen.findByRole('progressbar', { name: 'Document size' });
}

const entry = (over: Partial<ReviewEntry> = {}): ReviewEntry => ({
  rev: 4, agent: 'felix', doc: 'agents', author: 'agent:felix', author_kind: 'agent',
  note: 'tightened the rule', reviewed_by: '', reviewed_at: '0001-01-01T00:00:00Z',
  created_at: '2026-12-08T20:00:00Z', render_seq: 11, items: 3, managed: true, size: 1200,
  diff: {
    from_seq: 10, to_seq: 11, equal: false, additions: 2, deletions: 1, text: '',
    lines: [
      { kind: '-', line: 4, text: 'old rule' },
      { kind: '+', line: 4, text: 'new rule' },
      { kind: '+', line: 5, text: 'and one more' },
    ],
  },
  ...over,
});

beforeEach(async () => {
  routes();
  await loadSession();
});

describe('pure editor helpers', () => {
  it('keys items the way the server treats them as unique', () => {
    expect(keyOf({ kind: 'segment', segment: 'a' })).toBe('segment:a');
    expect(keyOf({ kind: 'override', segment: 'a', body: '', fork_rev: 1 })).toBe('override:a');
    expect(keyOf({ kind: 'block', id: 'b1', title: 't', body: '' })).toBe('block:b1');
  });

  it('moves an item to the position the list reports', () => {
    const items: Item[] = [
      { kind: 'segment', segment: 'a' },
      { kind: 'block', id: 'b', title: 'B', body: '' },
      { kind: 'block', id: 'c', title: 'C', body: '' },
    ];
    expect(moveItem(items, 'segment:a', 2).map(keyOf)).toEqual(['block:b', 'segment:a', 'block:c']);
    expect(moveItem(items, 'block:b', 3).map(keyOf)).toEqual(['segment:a', 'block:c', 'block:b']);
    // An unknown key changes nothing, and the same object comes back.
    expect(moveItem(items, 'block:nope', 1)).toBe(items);
  });

  it('makes a block id the server will accept as UUIDv7', () => {
    const id = newBlockId();
    expect(id).toMatch(/^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/);
    expect(newBlockId()).not.toBe(id);
  });

  it('drops the shared side when a draft is made editable', () => {
    const items = draftOf(composition().items);
    expect(items[0]).toEqual({ kind: 'segment', segment: 'red-lines' });
    expect(items[1]).toEqual({ kind: 'override', segment: 'own-rule', body: 'my own text', fork_rev: 2 });
    expect(items[2]).toMatchObject({ kind: 'block', title: 'Ship notes' });
  });

  it('checks a segment id against the published pattern', () => {
    expect(segmentIdOk('red-lines', config.segment_id_pattern)).toBe(true);
    expect(segmentIdOk('Red Lines', config.segment_id_pattern)).toBe(false);
    expect(segmentIdOk('a', config.segment_id_pattern)).toBe(false);
    // An unparseable pattern never blocks a save: the server is the authority.
    expect(segmentIdOk('anything', '[')).toBe(true);
  });

  it('counts followers and forks separately, never summed', () => {
    expect(usageLine(segmentRow())).toBe('used by 2 · 1 override');
    expect(usageLine(segmentRow({ overrides: 0 }))).toBe('2 compositions');
    expect(usageLine(segmentRow({ references: 1, overrides: 0 }))).toBe('1 composition');
  });
});

describe('Agents editor', () => {
  it('takes its limits from the config route, not from a number of its own', async () => {
    // The ceiling and the warning line both come from /config. Change the
    // server's numbers and the same composition reads differently: that is the
    // only way the two sides can be sure they still agree (D15).
    const small = { ...config, docs: { ...config.docs, agents: { unit: 'utf8_bytes', max: 1000, warn: 500, min_body: 256 } } };
    const bar = await openEditor(small);
    await waitFor(() => expect(bar).toHaveAttribute('aria-valuemax', '1000'));
    // A progress bar clamps its own fill at the ceiling, so the exact size is
    // stated beside it: an over-limit file has to read 1,200 of 1,000.
    expect(await screen.findByText(/1,200 of 1,000 bytes/)).toBeInTheDocument();
    expect(await screen.findByText(/Over the limit: the server will reject this save/)).toBeInTheDocument();
    expect(await screen.findByText(/1,200 .{0,4} 1,000 bytes/)).toBeInTheDocument();
  });

  it('requires a note before it will save, and sends the heads it read', async () => {
    const calls = routes({
      'PUT /api/compositions/felix/agents': () => ({ json: { comp_rev: 4, render: 10, size: 1300, digest: 'd', render_added: true, changed: [] } }),
    });
    await openEditor();
    const user = userEvent.setup();

    const save = screen.getByRole('button', { name: 'Save' });
    expect(save).toHaveAttribute('aria-disabled', 'true');
    // A change without a note is refused, and says why.
    await user.click(screen.getByRole('button', { name: 'Remove Ship notes' }));
    expect(save).toHaveAttribute('aria-disabled', 'true');
    expect(await screen.findByText('A note is required before saving.')).toBeInTheDocument();

    await user.type(screen.getByRole('textbox', { name: /What changed and why/ }), 'dropped the duplicate rule');
    await waitFor(() => expect(save).not.toHaveAttribute('aria-disabled', 'true'));
    await user.click(save);
    await waitFor(() => expect(calls.some((c) => c.method === 'PUT')).toBe(true));
    const put = calls.find((c) => c.method === 'PUT')!;
    expect(put.body).toMatchObject({ expected_comp_rev: 3, note: 'dropped the duplicate rule' });
    // The block this test removed is gone; the segment and the fork it did not
    // touch are sent untouched, with the heads the view read.
    expect((put.body as { items: Item[] }).items.map((i) => i.kind)).toEqual(['segment', 'override']);
    expect((put.body as { items: Item[] }).items[1]).toMatchObject({ segment: 'own-rule', fork_rev: 2 });
  });

  it('shows Reload when the save is stale, and reloads on request', async () => {
    const calls = routes({
      'PUT /api/compositions/felix/agents': () => ({ status: 409, json: { error: 'conflict', composition_rev: 7, segments: { 'red-lines': 9 } } }),
    });
    await openEditor();
    const user = userEvent.setup();
    await user.click(screen.getByRole('button', { name: 'Remove Ship notes' }));
    await user.type(screen.getByRole('textbox', { name: /What changed and why/ }), 'a reason');
    await user.click(screen.getByRole('button', { name: 'Save' }));

    // The 409 names what moved and offers the one safe action: reload.
    const banner = await screen.findByText(/This changed since you opened it/);
    expect(banner).toBeInTheDocument();
    expect(await screen.findByText(/It is now at revision 7; red-lines is now at revision 9/)).toBeInTheDocument();
    const before = calls.length;
    // The banner's own Reload, not the Save bar's "Discard changes": the two
    // do different things and must not share a name.
    await user.click(screen.getByRole('button', { name: 'Reload' }));
    await waitFor(() => expect(calls.length).toBeGreaterThan(before));
    // It did not quietly retry the write.
    expect(calls.filter((c) => c.method === 'PUT').length).toBe(1);
  });

  it('previews what the server would write, without writing', async () => {
    const calls = routes();
    await openEditor();
    const user = userEvent.setup();
    await user.click(screen.getByRole('button', { name: 'Remove Ship notes' }));
    // The preview is debounced, so it fires once typing settles.
    await waitFor(() => expect(calls.some((c) => c.url.startsWith('/api/instructions/preview'))).toBe(true));
    expect(await screen.findByLabelText('Rendered preview')).toHaveTextContent('# rendered');
    // Nothing was saved: every write in the log is a preview.
    expect(calls.some((c) => (c.method === 'PUT') || (c.method === 'POST' && !c.url.includes('preview')))).toBe(false);
  });

  it('warns from the preview when the file is over the limit', async () => {
    routes({
      'POST /api/instructions/preview': () => ({ json: { text: '', digest: '', size: 40000, unit: 'utf8_bytes', limit: 32768, warn: 24576, seq: 0, changed: true, errors: ['felix/agents rendered body is 40000 utf8_bytes; the maximum is 32768'] } }),
    });
    await openEditor();
    const user = userEvent.setup();
    await user.click(screen.getByRole('button', { name: 'Remove Ship notes' }));
    expect(await screen.findByText('This will not save')).toBeInTheDocument();
    expect(await screen.findByText(/the maximum is 32768/)).toBeInTheDocument();
  });

  it('promotes and discards an override from its own row', async () => {
    const calls = routes({
      'POST /api/segments/own-rule/promote': () => ({ json: { comp_rev: 4, segment_rev: 6, render: 10, size: 1300, digest: 'd', render_added: true, changed: [] } }),
      'POST /api/compositions/felix/agents/discard-override': () => ({ json: { comp_rev: 5, render: 11, size: 1300, digest: 'd', render_added: false, changed: [] } }),
    });
    await openEditor();
    const user = userEvent.setup();
    await user.click(screen.getByRole('button', { name: 'Promote' }));
    await waitFor(() => expect(calls.some((c) => c.url === '/api/segments/own-rule/promote')).toBe(true));
    // The heads sent are the ones this view read, and the shared rev is the
    // segment's current one, so a promote cannot silently overwrite a newer
    // shared revision (D18, D20).
    expect(calls.find((c) => c.url === '/api/segments/own-rule/promote')!.body).toMatchObject({
      agent: 'felix', doc: 'agents', expected_comp_rev: 3, expected_segment_rev: 5,
    });
    await user.click(await screen.findByRole('button', { name: 'Discard' }));
    await waitFor(() => expect(calls.some((c) => c.url.endsWith('/discard-override'))).toBe(true));
    expect(calls.find((c) => c.url.endsWith('/discard-override'))!.body).toMatchObject({
      expected_comp_rev: 3, segment: 'own-rule',
    });
  });

  it('says how far behind a fork is, from the shared revision', async () => {
    await openEditor();
    // drift 3 against shared rev 5, forked at 2.
    expect(await screen.findByText('Forked 3 behind')).toBeInTheDocument();
    expect(screen.getByText('Shared')).toBeInTheDocument();
    expect(screen.getByText('Own block')).toBeInTheDocument();
    expect(screen.getByText('Compare')).toBeInTheDocument();
  });

  it('lets an agent with no composition yet start from nothing', async () => {
    routes({ 'GET /api/compositions/felix/agents': () => ({ status: 404, json: { error: { code: 'not_found', message: 'Not found.' } } }) });
    renderIt();
    expect(await screen.findByText('Nothing in this file yet')).toBeInTheDocument();
    expect(screen.getByText('nothing composed yet')).toBeInTheDocument();
    // Saving the first composition says its head is 0, which is how the store
    // tells a create from a stale update.
    const calls = routes({ 'PUT /api/compositions/felix/agents': () => ({ json: { comp_rev: 1, render: 1, size: 600, digest: 'd', render_added: true, changed: [] } }) });
    const user = userEvent.setup();
    await user.click(screen.getByRole('button', { name: 'Add a block' }));
    await user.type(screen.getByRole('textbox', { name: /What changed and why/ }), 'first composition');
    await user.click(await screen.findByRole('button', { name: 'Save' }));
    await waitFor(() => expect(calls.some((c) => c.method === 'PUT')).toBe(true));
    expect((calls.find((c) => c.method === 'PUT')!.body as { expected_comp_rev: number }).expected_comp_rev).toBe(0);
  });

  it('lists only base agents, since a profile has no files of its own', async () => {
    routes({ 'GET /api/agents': () => ({ json: { agents: [
      { id: 'felix', first_seen_at: '', last_seen_at: '', assigned: [], served: [] },
      { id: 'felix@work', first_seen_at: '', last_seen_at: '', assigned: [], served: [] },
    ] } }) });
    await openEditor();
    // The picker shows the base agent; a profile has no composed files of its
    // own, so it is never offered.
    await screen.findByText('felix', { selector: '[role=combobox] *' });
    expect(screen.queryByText('felix@work')).not.toBeInTheDocument();
  });
});

// openReview installs the route table and returns its call log: the log has to
// come from the same mockFetch the screen actually uses, so it cannot be read
// from a different mockFetch call.
async function openReview(over: Record<string, (b: unknown) => { status?: number; json?: unknown }> = {}) {
  const log = routes(over);
  renderIt();
  const user = userEvent.setup();
  await user.click(await screen.findByRole('tab', { name: /Review/ }));
  return { user, log };
}

describe('review queue', () => {
  it('reverts to the revision before the one shown, against the current head', async () => {
    // The screen must read the current head before reverting (D18) rather than
    // trust what was on screen when the queue loaded.
    const { user, log } = await openReview({
      'GET /api/instructions/review': () => ({ json: { revisions: [entry({ rev: 6 })], count: 1 } }),
      'GET /api/compositions/felix/agents/revisions': () => ({ json: { items: [{ rev: 6, author: 'human:carlos', author_kind: 'human', note: '', reviewed_by: '', reviewed_at: '2026-12-08T21:00:00Z', created_at: '2026-12-08T21:00:00Z', render_seq: 12, items: 3 }] } }),
      'POST /api/compositions/felix/agents/revert': () => ({ json: { comp_rev: 7, render: 13, size: 1200, digest: 'd', render_added: true, changed: [] } }),
    });
    await screen.findByText('tightened the rule');
    await user.click(screen.getByRole('button', { name: 'Revert' }));
    await waitFor(() => expect(log.some((c) => c.url.endsWith('/revert'))).toBe(true));
    // Target is rev 5, the text just before the entry shown, and the head is
    // the 6 read fresh rather than anything the queue row carried.
    expect(log.find((c) => c.url.endsWith('/revert'))!.body).toEqual({
      expected_comp_rev: 6, to_rev: 5, note: 'revert from the review queue',
    });
    expect(log.some((c) => c.method === 'GET' && c.url.includes('/revisions'))).toBe(true);
  });

  it('reads the diff the server compared, and shows both sides', async () => {
    const { user } = await openReview({
      'GET /api/instructions/review': () => ({ json: { revisions: [entry()], count: 1 } }),
    });
    await user.click(await screen.findByRole('button', { name: 'Read the change' }));
    const group = await screen.findByRole('group', { name: 'Change from the previous version' });
    expect(within(group).getByText('+2')).toBeInTheDocument();
    expect(within(group).getByText('-1')).toBeInTheDocument();
    expect(within(group).getByText('old rule')).toBeInTheDocument();
    expect(within(group).getByText('new rule')).toBeInTheDocument();
    // Removed and added lines are distinguishable by class, not colour alone.
    const lines = group.querySelectorAll('li');
    expect(lines[0].className).toContain('diff-del');
    expect(lines[1].className).toContain('diff-add');
  });

  it('says when a revision changed no text instead of showing an empty diff', async () => {
    const { user } = await openReview({
      'GET /api/instructions/review': () => ({ json: { revisions: [entry({ diff: { from_seq: 0, to_seq: 0, equal: true, additions: 0, deletions: 0, lines: [], text: '' } })], count: 1 } }),
    });
    await user.click(await screen.findByRole('button', { name: 'Read the change' }));
    expect(await screen.findByText('This revision changed no text, so there is nothing to read.')).toBeInTheDocument();
  });

  it('marks a change kept and puts the queue count on the tab', async () => {
    const log = routes({ 'GET /api/instructions/review': () => ({ json: { revisions: [entry()], count: 3 } }) });
    renderIt();
    // The badge counts the whole queue, not the page.
    const tab = await screen.findByRole('tab', { name: /Review/ });
    expect(within(tab).getByText('3')).toBeInTheDocument();
    const user = userEvent.setup();
    await user.click(tab);
    await user.click(await screen.findByRole('button', { name: 'Keep' }));
    await waitFor(() => expect(log.some((c) => c.method === 'POST' && c.url.endsWith('/revisions/4/review'))).toBe(true));
  });
});

describe('segments', () => {
  it('opens a segment and reports its followers and forks', async () => {
    const log = routes({
      'GET /api/segments/red-lines': () => ({ json: {
        id: 'red-lines', title: 'Red lines', rev: 4, archived: false, references: 2, override_count: 1, size: 640,
        body: 'Do not touch the deploy scripts.',
        revisions: [
          { segment_id: 'red-lines', rev: 4, body: 'Do not touch the deploy scripts.', author: 'human:carlos', promoted_from: '', created_at: '2026-12-05T20:00:00Z' },
          { segment_id: 'red-lines', rev: 3, body: 'Older text.', author: 'agent:felix', promoted_from: 'felix/agents@2', created_at: '2026-12-01T20:00:00Z' },
        ],
        overrides: [{ agent: 'oli', doc: 'agents', comp_rev: 2, fork_rev: 2, drift: 2, size: 300, body: 'oli own', managed: false }],
        followers: [{ agent: 'felix', doc: 'agents', comp_rev: 3, managed: true }],
      } }),
    });
    renderIt();
    const user = userEvent.setup();
    await user.click(await screen.findByRole('tab', { name: /Segments/ }));
    await user.click(await screen.findByRole('button', { name: 'Open Red lines' }));
    expect(await screen.findByText('Do not touch the deploy scripts.')).toBeInTheDocument();
    expect(await screen.findByText(/oli/)).toBeInTheDocument();
    expect(screen.getByText('2 revisions behind')).toBeInTheDocument();
    expect(log.some((c) => c.url === '/api/segments/red-lines')).toBe(true);
  });

  it('refuses to archive a segment that is still referenced, and explains why', async () => {
    routes({
      'GET /api/segments/red-lines': () => ({ json: {
        id: 'red-lines', title: 'Red lines', rev: 4, archived: false, references: 3, override_count: 0, size: 640, body: 'x',
        revisions: [], overrides: [], followers: [],
      } }),
    });
    renderIt();
    const user = userEvent.setup();
    await user.click(await screen.findByRole('tab', { name: /Segments/ }));
    await user.click(await screen.findByRole('button', { name: 'Open Red lines' }));
    const archive = await screen.findByRole('button', { name: 'Archive' });
    // Disabled with the reason, rather than a button that only fails when
    // clicked (D21).
    expect(archive).toHaveAttribute('aria-disabled', 'true');
    // The reason is reachable without a pointer: the button points at it with
    // aria-describedby, so a keyboard or screen-reader user hears it too.
    const describedBy = archive.getAttribute('aria-describedby');
    expect(describedBy).toBeTruthy();
    const reason = describedBy!.split(' ').map((id) => document.getElementById(id)?.textContent ?? '').join(' ');
    expect(reason).toMatch(/Still referenced by 3 composition/);
  });

  it('creates a segment only when the id matches the server pattern', async () => {
    const log = routes({ 'POST /api/segments': () => ({ json: { comp_rev: 0, segment_rev: 1, render: 0, size: 10, digest: 'd', render_added: false, changed: [] } }) });
    renderIt();
    const user = userEvent.setup();
    await user.click(await screen.findByRole('tab', { name: /Segments/ }));
    await user.click(await screen.findByRole('button', { name: 'New segment' }));
    const create = screen.getByRole('button', { name: 'Create' });
    expect(create).toHaveAttribute('aria-disabled', 'true');
    await user.type(screen.getByRole('textbox', { name: /^ID/ }), 'Bad Id');
    const idErrors = await screen.findAllByText(/Use lowercase letters, digits and dashes/);
    expect(idErrors.length).toBeGreaterThan(0);
    expect(create).toHaveAttribute('aria-disabled', 'true');
    const idBox = screen.getByRole('textbox', { name: /^ID/ });
    await user.clear(idBox);
    await user.type(idBox, 'deploy-rules');
    await user.type(screen.getByRole('textbox', { name: /^Title/ }), 'Deploy rules');
    await user.type(screen.getByRole('textbox', { name: /^Body/ }), 'Never run deploy from a laptop.');
    await waitFor(() => expect(create).not.toHaveAttribute('aria-disabled', 'true'));
    await user.click(create);
    await waitFor(() => expect(log.some((c) => c.method === 'POST' && c.url === '/api/segments')).toBe(true));
    expect(log.find((c) => c.method === 'POST')!.body).toMatchObject({ id: 'deploy-rules', title: 'Deploy rules' });
  });
});

describe('agent overview', () => {
  it('shows each file\u2019s managed state, size, stale flag and review count', async () => {
    routes({
      'GET /api/instructions/status': () => ({ json: { items: [
        statusRow({ doc: 'agents', managed: true, size: 1200, stale: false, unreviewed: 2 }),
        statusRow({ doc: 'soul', managed: false, size: 900, unit: 'utf16_code_units', limit: 16000, warn: 12000, stale: true, unreviewed: 0 }),
      ] } }),
    });
    await openEditor();
    // The four files each get a chip; a doc with no composition says so rather
    // than showing a zero that would read like an empty file.
    expect(await screen.findByText(/AGENTS.md · 1,200\/32,768 bytes · 2 to review/)).toBeInTheDocument();
    expect(screen.getByText(/SOUL.md · 900\/16,000 units · unmanaged · stale/)).toBeInTheDocument();
    expect(screen.getByText('IDENTITY.md: not composed')).toBeInTheDocument();
    expect(screen.getByText('USER.md: not composed')).toBeInTheDocument();
  });

  it('opens the chosen agent in the editor from its row', async () => {
    routes({
      'GET /api/agents': () => ({ json: { agents: [
        { id: 'felix', first_seen_at: '', last_seen_at: '', assigned: [], served: [] },
        { id: 'oli', first_seen_at: '', last_seen_at: '', assigned: [], served: [] },
      ] } }),
      'GET /api/instructions/status': () => ({ json: { items: [
        statusRow({ agent: 'felix' }), statusRow({ agent: 'oli' }),
      ] } }),
      'GET /api/compositions/oli/agents': () => ({ json: composition({ agent: 'oli', comp_rev: 11 }) }),
    });
    await openEditor();
    const user = userEvent.setup();
    await user.click(await screen.findByRole('button', { name: 'Edit oli' }));
    // Picking an agent in the overview drives the editor, including the heads
    // a later save is based on.
    await waitFor(() => expect(screen.getByText('composition revision 11')).toBeInTheDocument());
  });

  it('says so when nothing has been composed yet', async () => {
    routes({ 'GET /api/instructions/status': () => ({ json: { items: [] } }) });
    renderIt();
    expect(await screen.findByText('No composed files yet')).toBeInTheDocument();
  });
});

describe('revert confirmation', () => {
  const revs = (rows: unknown[]) => ({ json: { items: rows } });
  const rev = (n: number, over: Record<string, unknown> = {}) => ({
    rev: n, author: 'human:carlos', author_kind: 'human', note: '', reviewed_by: '',
    reviewed_at: '2026-12-08T21:00:00Z', created_at: '2026-12-08T21:00:00Z', render_seq: n + 7, items: 3, ...over,
  });

  it('reverts in one click when the entry is still the current head', async () => {
    const { user, log } = await openReview({
      'GET /api/instructions/review': () => ({ json: { revisions: [entry({ rev: 6 })], count: 1 } }),
      'GET /api/compositions/felix/agents/revisions': () => revs([rev(6), rev(5)]),
      'POST /api/compositions/felix/agents/revert': () => ({ json: { comp_rev: 7, render: 13, size: 1200, digest: 'd', render_added: true, changed: [] } }),
    });
    await screen.findByText('tightened the rule');
    await user.click(screen.getByRole('button', { name: 'Revert' }));
    await waitFor(() => expect(log.some((c) => c.url.endsWith('/revert'))).toBe(true));
    // No second click was needed, and the heads are the current 6 against a
    // target of 5.
    expect(log.find((c) => c.url.endsWith('/revert'))!.body).toMatchObject({ expected_comp_rev: 6, to_rev: 5 });
    expect(screen.queryByText(/would pass over/)).not.toBeInTheDocument();
  });

  it('stops and names the newer revisions before reverting past them', async () => {
    const { user, log } = await openReview({
      'GET /api/instructions/review': () => ({ json: { revisions: [entry({ rev: 4 })], count: 1 } }),
      'GET /api/compositions/felix/agents/revisions': () => revs([rev(7), rev(6, { author_kind: 'agent', author: 'agent:felix', note: 'added the deploy rule' }), rev(5)]),
      'POST /api/compositions/felix/agents/revert': () => ({ json: { comp_rev: 8, render: 14, size: 1200, digest: 'd', render_added: true, changed: [] } }),
    });
    await screen.findByText('tightened the rule');
    await user.click(screen.getByRole('button', { name: 'Revert' }));
    // The plan asks for a second confirmation when newer revisions exist, and
    // for them to be shown: a bare "are you sure" over a number nobody can see
    // is not a confirmation.
    expect(await screen.findByText(/This would pass over 3 newer revisions/)).toBeInTheDocument();
    expect(await screen.findByText(/added the deploy rule/)).toBeInTheDocument();
    // Nothing was written yet.
    expect(log.some((c) => c.url.endsWith('/revert'))).toBe(false);
    await user.click(screen.getByRole('button', { name: 'Cancel' }));
    expect(screen.queryByText(/would pass over/)).not.toBeInTheDocument();
    expect(log.some((c) => c.url.endsWith('/revert'))).toBe(false);
    // Second time, confirmed: still based on the head just read, not on the
    // queue row.
    await user.click(screen.getByRole('button', { name: 'Revert' }));
    await screen.findByText(/This would pass over 3 newer revisions/);
    await user.click(screen.getByRole('button', { name: 'Revert anyway' }));
    await waitFor(() => expect(log.some((c) => c.url.endsWith('/revert'))).toBe(true));
    expect(log.find((c) => c.url.endsWith('/revert'))!.body).toMatchObject({ expected_comp_rev: 7, to_rev: 3 });
  });
});

describe('access', () => {
  it('says the screens are not open rather than showing a broken editor', () => {
    render(<Theme theme={neutralTheme} mode="light"><Instructions config={null} error={null} retry={() => undefined} /></Theme>);
    expect(screen.getByText('Instructions are not open to you')).toBeInTheDocument();
    expect(screen.queryByRole('tab')).not.toBeInTheDocument();
  });

  it('offers a retry when the config read failed', async () => {
    const retry = () => undefined;
    render(<Theme theme={neutralTheme} mode="light"><Instructions config={null} error={'The service is not reachable'} retry={retry} /></Theme>);
    expect(await screen.findByText('The service is not reachable')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Retry' })).toBeInTheDocument();
  });
});

describe('conflict error', () => {
  it('keeps the heads on the error so any screen can react', () => {
    const e = new ConflictError(7, { 'red-lines': 9 });
    expect(isConflict(e)).toBe(true);
    expect(e.compositionRev).toBe(7);
    expect(e.segments['red-lines']).toBe(9);
    expect(e.message).toContain('revision 7');
    expect(e.message).toContain('red-lines is now at revision 9');
    // A plain 409 with no heads is not a conflict this shape.
    expect(isConflict(new ApiError(409, 'shrink', 'too small'))).toBe(false);
  });
});
