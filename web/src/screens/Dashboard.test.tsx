import { describe, expect, it } from 'vitest';
import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { Theme } from '@astryxdesign/core/theme';
import { neutralTheme } from '@astryxdesign/theme-neutral/built';
import { Dashboard } from './Dashboard';
import { mockFetch } from '../test/fetch';
import { sourceHref, routeFromHash, agentHref } from '../routing';

const show = () => render(<Theme theme={neutralTheme} mode="light"><Dashboard selfSubject="s" /></Theme>);
const unavailable = { status: 503, json: { error: { message: 'Try again later.' } } };
const first = { id: 'kit', status: 'serving', serving_sha: 'abc', last_poll_at: '', skills:[{}], invalid_skills:[{dir:'bad'}] };
describe('status and deep links', () => {
  it('keeps health usable when audit fails, retrying only audit', async () => {
    let failed = true;
    const calls = mockFetch({
      'GET /api/sources': () => ({ json:{ sources:[first, { ...first, id:'gh', status:'flagged', serving_sha:'' }] } }),
      'GET /api/agents': () => ({ json:{ agents:[{id:'a@b', assigned:['gh/k'], served:[]}] } }),
      'GET /api/activity': () => failed ? unavailable : ({json:{activity:[]}}),
    });
    show();
    expect(await screen.findByText('1 valid held back · 2 invalid')).toBeVisible();
    expect(screen.getByRole('link',{name:/gh is flagged/})).toHaveAttribute('href',sourceHref('gh', true));
    expect(screen.getByRole('link',{name:/kit: 1 invalid/})).toHaveAttribute('href',sourceHref('kit'));
    expect(screen.getByRole('link',{name:/a@b gets/})).toHaveAttribute('href',agentHref('a@b'));
    expect(routeFromHash(agentHref('a@b'))).toBe('agents');
    expect(screen.getByText('Couldn’t load recent changes')).toBeVisible();
    failed = false;
    await userEvent.click(screen.getByRole('button',{name:'Retry'}));
    expect(await screen.findByText('Nothing yet.')).toBeVisible();
    expect(screen.queryByText('Couldn’t load recent changes')).toBeNull();
    expect(calls.filter(c=>c.url==='/api/sources')).toHaveLength(1);
  });
  it('keeps a failed initial health load actionable and clears the error on retry', async () => {
    let failed = true;
    mockFetch({
      'GET /api/sources': () => failed ? unavailable : ({json:{sources:[]}}),
      'GET /api/agents': () => ({json:{agents:[]}}), 'GET /api/activity': () => ({json:{activity:[]}}),
    });
    show();
    expect(await screen.findByText('Couldn’t load source and agent health')).toBeVisible();
    expect(screen.queryByLabelText('Loading status')).toBeNull();
    expect(screen.getByRole('button',{name:'Reload'})).toBeVisible();
    failed = false;
    await userEvent.click(screen.getByRole('button',{name:'Retry'}));
    expect(await screen.findByText('All clear')).toBeVisible();
    expect(screen.queryByText('Couldn’t load source and agent health')).toBeNull();
  });
});
