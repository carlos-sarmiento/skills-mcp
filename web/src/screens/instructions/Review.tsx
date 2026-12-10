// Review queue. An agent changed a document; here the owner reads what
// moved and either puts the text back or accepts it. Reverting appends a new
// revision with the older items and re-renders (D22): nothing is deleted, and
// the agent whose file moved is notified. Accepting marks that revision
// reviewed, which is what the tab badge counts down.
import { useCallback, useEffect, useState } from 'react';
import { VStack, HStack } from '@astryxdesign/core/Layout';
import { Heading, Text } from '@astryxdesign/core/Text';
import { Badge } from '@astryxdesign/core/Badge';
import { Button } from '@astryxdesign/core/Button';
import { Card } from '@astryxdesign/core/Card';
import { EmptyState } from '@astryxdesign/core/EmptyState';
import { Spinner } from '@astryxdesign/core/Spinner';
import { Banner } from '@astryxdesign/core/Banner';
import { instructionsApi, type ReviewEntry, type RevisionRow } from '../../instructionsApi';
import { errorMessage } from '../../api';
import { ErrorBanner } from '../../components/ErrorBanner';
import { CardList } from '../../components/CardList';
import type { TableColumn } from '@astryxdesign/core/Table';
import { useNarrow } from '../../media';
import { AuthorBadge, DiffView, docLabel } from './shared';
import { absoluteTime, relativeTime } from '../../format';

type Row = ReviewEntry & Record<string, unknown>;

const PAGE = 20;

export function Review({ onChanged }: { onChanged: () => void }) {
  const [entries, setEntries] = useState<ReviewEntry[] | null>(null);
  const [count, setCount] = useState(0);
  const [cursor, setCursor] = useState<string | undefined>(undefined);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState<string | null>(null);
  const [open, setOpen] = useState<string | null>(null);
  // confirm holds a revert that would pass over newer revisions, so the
  // person sees those revisions before the second click commits it.
  const [confirm, setConfirm] = useState<null | { entry: ReviewEntry; basedOn: number; newer: RevisionRow[] }>(null);
  const [reload, setReload] = useState(0);
  const narrow = useNarrow();

  const load = useCallback(() => {
    instructionsApi
      .reviewQueue(PAGE)
      .then((p) => {
        setEntries(p.revisions);
        setCount(p.count);
        setCursor(p.next_cursor);
      })
      .catch((e) => setError(errorMessage(e)));
  }, []);
  useEffect(load, [load, reload]);

  // onChanged lifts the new count to the tab badge after a revert or a Keep,
  // so the number on the tab matches what is actually left to do.
  useEffect(() => { onChanged(); }, [onChanged, reload]);

  const more = () => {
    if (!cursor) return;
    instructionsApi.reviewQueue(PAGE, cursor).then((p) => {
      setEntries((prev) => [...(prev ?? []), ...p.revisions]);
      setCursor(p.next_cursor);
    }, (e) => setError(errorMessage(e)));
  };

  // head reads the composition's current revisions: a revert must say which
  // head it was based on (D18), and the queue lists revisions, not heads. Two
  // are read because a revert past the newest revision needs confirmation.
  const head = async (agent: string, doc: ReviewEntry['doc']) => {
    const r = await instructionsApi.revisions(agent, doc, 20);
    if (r.items.length === 0) throw new Error('This composition has no revisions any more.');
    return { current: r.items[0].rev, rows: r.items };
  };

  const write = async (e: ReviewEntry, basedOn: number) => {
    await instructionsApi.revert(e.agent, e.doc, basedOn, e.rev - 1, 'revert from the review queue');
    setReload((n) => n + 1);
  };

  const revert = async (e: ReviewEntry) => {
    const key = e.agent + '/' + e.doc + '#' + e.rev;
    setBusy(key);
    setError(null);
    setConfirm(null);
    try {
      const h = await head(e.agent, e.doc);
      // The entry being the current head is the ordinary case: one click.
      if (h.current === e.rev) {
        await write(e, h.current);
        return;
      }
      // Otherwise this would undo work done after the change in front of you.
      // Show what is newer and make the second click be an informed one.
      const newer = h.rows.filter((x) => x.rev > e.rev);
      if (newer.length === 0) {
        // The head moved without a visible revision, so say what it moved to.
        setConfirm({ entry: e, basedOn: h.current, newer: [] });
        return;
      }
      setConfirm({ entry: e, basedOn: h.current, newer });
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setBusy(null);
    }
  };

  const confirmRevert = async () => {
    if (!confirm) return;
    const { entry, basedOn } = confirm;
    setBusy(entry.agent + '/' + entry.doc + '#' + entry.rev);
    try {
      await write(entry, basedOn);
      setConfirm(null);
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setBusy(null);
    }
  };

  const keep = async (e: ReviewEntry) => {
    const key = e.agent + '/' + e.doc + '#' + e.rev;
    setBusy(key);
    setError(null);
    try {
      await instructionsApi.markReviewed(e.agent, e.doc, e.rev);
      setReload((n) => n + 1);
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setBusy(null);
    }
  };

  if (!entries && !error) return <Spinner label="Loading the review queue" />;

  const columns: TableColumn<Row>[] = [
    { key: 'who', header: 'Agent', renderCell: (r) => <Text weight="semibold">{r.agent}</Text> },
    { key: 'doc', header: 'File', renderCell: (r) => <Badge variant="neutral" label={docLabel(r.doc)} /> },
    {
      key: 'when', header: 'Changed', renderCell: (r) => (
        <span title={absoluteTime(r.created_at)}><Text type="supporting" color="secondary">{relativeTime(r.created_at)}</Text></span>
      ),
    },
    {
      key: 'actions', header: '', renderCell: (r) => {
        const key = r.agent + '/' + r.doc + '#' + r.rev;
        const isOpen = open === key;
        return (
          <HStack gap={2} wrap="wrap">
            <Button label={isOpen ? 'Hide' : 'Read the change'} size="sm" variant="secondary"
              onClick={() => setOpen(isOpen ? null : key)} />
            <Button label="Revert" size="sm" variant="secondary"
              isLoading={busy === key} isDisabled={busy !== null}
              onClick={() => void revert(r)}
              tooltip={'Put back the text as it was in revision ' + (r.rev - 1) + '. This adds a new revision; nothing is deleted.'} />
            <Button label="Keep" size="sm" variant="secondary"
              isLoading={busy === key} isDisabled={busy !== null}
              onClick={() => void keep(r)}
              tooltip="Accept this change and clear it from the queue." />
          </HStack>
        );
      },
    },
  ];

  return (
    <VStack gap={4}>
      <div>
        <Heading level={2}>Review</Heading>
        <Text color="secondary">
          {count === 0
            ? 'Every agent change has been looked at.'
            : count + ' agent change' + (count === 1 ? '' : 's') + ' waiting. Reverting puts the earlier text back and tells the agent.'}
        </Text>
      </div>
      <ErrorBanner error={error} onDismiss={() => setError(null)} onRetry={load} />
      {entries && entries.length === 0 && (
        <EmptyState title="Nothing to review" description="An agent's own edit to AGENTS.md, SOUL.md, IDENTITY.md or USER.md lands here." />
      )}
      {entries && entries.length > 0 && (
        <>
          {narrow ? (
            <CardList rows={entries} columns={columns} rowKey={(r) => r.agent + '/' + r.doc + '#' + r.rev} label="Changes to review" inline={['doc', 'when']} />
          ) : (
            <ul className="review-list" aria-label="Changes to review">
              {entries.map((e) => {
                const key = e.agent + '/' + e.doc + '#' + e.rev;
                return (
                  <li key={key} className="review-item">
                    <HStack gap={3} wrap="wrap" align="center">
                      <Text weight="semibold">{e.agent}</Text>
                      <Badge variant="neutral" label={docLabel(e.doc)} />
                      <AuthorBadge kind={e.author_kind} />
                      {e.managed && <Badge variant="info" label="Managed" />}
                      <span title={absoluteTime(e.created_at)}><Text type="supporting" color="secondary">
                        revision {e.rev} · {relativeTime(e.created_at)} · {e.items} blocks
                      </Text></span>
                      <span className="review-actions">
                        <Button label={open === key ? 'Hide the change' : 'Read the change'} size="sm" variant="secondary"
                          onClick={() => setOpen(open === key ? null : key)} />
                        <Button label="Revert" size="sm" variant="secondary"
                          isLoading={busy === key} isDisabled={busy !== null} onClick={() => void revert(e)}
                          tooltip={'Put back the text as it was in revision ' + (e.rev - 1) + '. This adds a new revision; nothing is deleted.'} />
                        <Button label="Keep" size="sm" variant="secondary"
                          isLoading={busy === key} isDisabled={busy !== null} onClick={() => void keep(e)}
                          tooltip="Accept this change and clear it from the queue." />
                      </span>
                    </HStack>
                    {e.note && (
                      <div className="review-note">
                        <Text type="supporting" color="secondary">{e.author} said</Text>
                        <Text type="body">{e.note}</Text>
                      </div>
                    )}
                    {open === key && (
                      <Card padding={3}>
                        <DiffView diff={e.diff} empty="This revision changed no text, so there is nothing to read." />
                      </Card>
                    )}
                  </li>
                );
              })}
            </ul>
          )}
          {cursor && <div><Button label="Show older" variant="secondary" onClick={more} /></div>}
        </>
      )}
      {confirm && (
        <Banner status="warning" title={'This would pass over ' + (confirm.newer.length === 1 ? '1 newer revision' : confirm.newer.length + ' newer revisions')}
          description={confirm.newer.length === 0
            ? 'The current revision is ' + confirm.basedOn + ', newer than the ' + confirm.entry.rev + ' you are looking at, and no later revision is listed. Reverting still puts revision ' + (confirm.entry.rev - 1) + ' back as a new revision.'
            : 'Reverting this one puts revision ' + (confirm.entry.rev - 1) + " back and adds it as a new revision. It does not delete the revisions below, but the text those later revisions changed is what comes back, so their effect disappears from the agent's file."}
          endContent={
            <HStack gap={2} wrap="wrap">
              <Button label="Revert anyway" variant="primary" isLoading={busy !== null}
                onClick={() => void confirmRevert()} />
              <Button label="Cancel" variant="secondary" onClick={() => setConfirm(null)} />
            </HStack>
          } />
      )}
      {confirm && confirm.newer.length > 0 && (
        <Card padding={4}>
          <VStack gap={2}>
            <Text weight="semibold">Newer revisions on {confirm.entry.agent}/{docLabel(confirm.entry.doc)}</Text>
            <ul className="revision-list">
              {confirm.newer.map((r) => (
                <li key={r.rev}>
                  <Text type="supporting" color="secondary">
                    revision {r.rev} · {r.author_kind === 'human' ? 'you' : 'an agent'}
                    {r.note ? ' · ' + r.note : ''} · {relativeTime(r.created_at)}
                  </Text>
                </li>
              ))}
            </ul>
          </VStack>
        </Card>
      )}
      {count > 0 && (
        <Banner status="info" title="Reverting is not deleting"
          description="A revert adds a new revision that carries the older text, marks itself reviewed, and re-renders the agent's file. The revision you reverted from stays in the history, so it can be reverted too." />
      )}
    </VStack>
  );
}
