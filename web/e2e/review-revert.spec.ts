// One Playwright case over the Review queue's revert flow, driving the real
// built app in a real browser against e2e/stub-server.mjs.
//
// Why this case and not another: the revert path is where the whole design
// concentrates. The queue shows a revision, but a revert must be based on the
// composition's *current* head (D18), must target the revision before the one
// shown (D22), must ask first when it would pass over newer revisions, must be
// a real write, and must leave the queue and the badge empty afterwards. Each
// of those is a place a screen can look right and be wrong, and none can be
// checked without a browser: the badge, the confirm step, the re-read after the
// write, and the request the button actually sent.
//
// CI does not run this (see the PR body): the web job has no browser. Run it
// with: pnpm build && pnpm test:e2e
import { expect, test } from '@playwright/test';

const BASE = 'http://127.0.0.1:' + (process.env.E2E_PORT ?? 4317);

type Call = { method: string; path: string; query: Record<string, string>; body?: Record<string, unknown> };

test.beforeEach(async ({ request }) => {
  // A fresh queue and an empty call log for every case.
  await request.post(BASE + '/__reset');
});

test('reverting an agent change confirms against the current head and empties the queue', async ({ page }) => {
  await page.goto(BASE + '/#/instructions');

  // The nav only offers Instructions when /api/instructions/config says this
  // person is an instruction admin (D25), so reaching the screens at all is
  // part of what this checks.
  const reviewTab = page.getByRole('tab', { name: /Review/ });
  await expect(reviewTab).toBeVisible();
  // The badge counts the whole queue before the tab is opened: that is the
  // point of a badge.
  await expect(reviewTab).toContainText('1');

  await reviewTab.click();
  await expect(page.getByText('tightened the deploy rule')).toBeVisible();
  await expect(page.getByText(/1 agent change waiting/)).toBeVisible();

  // Read the change first: the diff is what a person decides on, and it comes
  // from the server comparing stored renders (D10), not from a re-render.
  await page.getByRole('button', { name: 'Read the change' }).click();
  const diff = page.getByRole('group', { name: 'Change from the previous version' });
  await expect(diff).toBeVisible();
  await expect(diff.getByText('Deploy only from the runner, after the checks pass.')).toBeVisible();
  await expect(diff.locator('.diff-del').first()).toContainText('Deploy only from the runner.');

  // The composition's head is ahead of this entry, so one click must not write.
  await page.getByRole('button', { name: 'Revert' }).click();
  await expect(page.getByText(/This would pass over 2 newer revisions/)).toBeVisible();
  // The newer revisions are named, not merely counted: a bare "are you sure"
  // over a number nobody can read is not a confirmation.
  await expect(page.getByText('added the deploy rule')).toBeVisible();
  let calls = (await (await page.request.get(BASE + '/__calls')).json()).calls as Call[];
  expect(calls.filter((c) => c.method === 'POST' && c.path.endsWith('/revert'))).toHaveLength(0);

  await page.getByRole('button', { name: 'Revert anyway' }).click();

  // The queue empties and the badge goes with it, which only happens if the
  // screen re-read after the write.
  await expect(page.getByRole('heading', { name: 'Nothing to review' })).toBeVisible();
  await expect(page.getByRole('tab', { name: /Review/ })).not.toContainText('1');

  // What the buttons actually sent. Two things matter here and neither is
  // visible on screen: the head is 6, read fresh from the revisions route
  // rather than copied from the queue row's rev 4 (D18), and the target is 3,
  // the text just before the change shown (D22).
  calls = (await (await page.request.get(BASE + '/__calls')).json()).calls as Call[];
  const head = calls.filter((c) => c.method === 'GET' && c.path.endsWith('/revisions'));
  expect(head.length, 'the screen must read the current head before reverting').toBeGreaterThan(0);
  const revert = calls.filter((c) => c.method === 'POST' && c.path.endsWith('/revert'));
  expect(revert).toHaveLength(1);
  expect(revert[0].body).toMatchObject({ expected_comp_rev: 6, to_rev: 3 });
});
