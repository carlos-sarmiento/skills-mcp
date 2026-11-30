import { useCallback, useEffect, useMemo, useState } from 'react';
import { VStack, HStack } from '@astryxdesign/core/Layout';
import { Heading, Text } from '@astryxdesign/core/Text';
import { Table, pixel, type TableColumn } from '@astryxdesign/core/Table';
import { Button } from '@astryxdesign/core/Button';
import { Banner } from '@astryxdesign/core/Banner';
import { Dialog, DialogHeader } from '@astryxdesign/core/Dialog';
import { Drawer, DrawerHeader } from '@astryxdesign/core/Drawer';
import { EmptyState } from '@astryxdesign/core/EmptyState';
import { Spinner } from '@astryxdesign/core/Spinner';
import { Token } from '@astryxdesign/core/Token';
import { Link } from '@astryxdesign/core/Link';
import { Badge } from '@astryxdesign/core/Badge';
import { api, errorMessage, type Source } from '../api';
import { absoluteTime, relativeTime, shortSha, statusInfo } from '../format';
import { StatusBadge } from '../components/StatusBadge';
import { ErrorBanner } from '../components/ErrorBanner';
import type { ReaderTarget } from '../components/SkillReader';
import { SourceForm } from './SourceForm';
import { clearHashParams, useHashParams } from '../routing';
import { useNarrow } from '../media';
import { CardList } from '../components/CardList';
import { byNumber, byText, byTime, SortControl, sortOptions, useSortedRows, type Comparators } from '../sorting';

type Row = Source & Record<string, unknown>;

// sourceComparators sort every Sources column except Actions. Status sorts by
// its label; Version by the served commit's date (nothing served sorts oldest).
export const sourceComparators: Comparators<Row> = {
  id: byText((s) => s.id),
  kind: byText((s) => (s.kind === 'github' ? 'GitHub' : 'Internal')),
  status: byText((s) => statusInfo[s.status]?.label ?? s.status),
  skills: byNumber((s) => s.skills.length),
  commit_at: byTime((s) => (s.serving_sha ? s.commit_at : '')),
  last_poll_at: byTime((s) => s.last_poll_at),
};

export function flaggedCount(s: Source): number {
  return s.scan?.results.filter((r) => r.verdict === 'flagged').length ?? 0;
}

export function Sources({ onOpenSkill }: { onOpenSkill: (t: ReaderTarget) => void }) {
  const [sources, setSources] = useState<Source[] | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState<Set<string>>(new Set());
  const [refreshingAll, setRefreshingAll] = useState(false);
  const [formOpen, setFormOpen] = useState(false);
  const [editing, setEditing] = useState<Source | null>(null);
  const [detailsId, setDetailsId] = useState<string | null>(null);
  const [approving, setApproving] = useState<Source | null>(null);
  const [removing, setRemoving] = useState<Source | null>(null);

  const load = useCallback(() => {
    api
      .sources()
      .then(setSources)
      .catch((e) => setError(errorMessage(e)));
  }, []);
  useEffect(load, [load]);

  // A deep link (#/sources?id=kit, or &review=1 from a Status alert) opens
  // that source's details, or its review when it is still flagged.
  // A new source shows "not checked yet" until its first check finishes in the
  // background; poll until no source is waiting so it updates by itself.
  const waiting = sources?.some((x) => x.status === 'never_synced' || x.status === 'scan_pending') ?? false;
  // An interval, not a one-shot re-armed by each result: a failed read must
  // not end the polling.
  useEffect(() => {
    if (!waiting) return;
    const t = window.setInterval(load, 5000);
    return () => window.clearInterval(t);
  }, [waiting, load]);
  const narrow = useNarrow();

  const params = useHashParams();
  const linkedId = params.get('id');
  const linkedReview = params.get('review') === '1';
  useEffect(() => {
    if (!linkedId || !sources) return;
    const target = sources.find((x) => x.id === linkedId);
    if (target && linkedReview && target.status === 'flagged') setApproving(target);
    else if (target) setDetailsId(target.id);
    else setError(`Source ${linkedId} no longer exists.`);
    clearHashParams();
  }, [linkedId, linkedReview, sources]);

  const replace = (s: Source) => setSources((cur) => (cur ? cur.map((x) => (x.id === s.id ? s : x)) : [s]));

  // run performs one source action and reports whether it succeeded, so a
  // caller only closes its dialog or drops the row after the server agreed.
  const run = async (id: string, op: () => Promise<Source | void>): Promise<boolean> => {
    setBusy((b) => new Set(b).add(id));
    setError(null);
    try {
      const s = await op();
      if (s) replace(s);
      return true;
    } catch (e) {
      setError(errorMessage(e));
      return false;
    } finally {
      setBusy((b) => {
        const n = new Set(b);
        n.delete(id);
        return n;
      });
    }
  };

  const refreshAll = async () => {
    setRefreshingAll(true);
    setError(null);
    try {
      setSources(await api.refreshAll());
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setRefreshingAll(false);
    }
  };

  const details = sources?.find((s) => s.id === detailsId) ?? null;
  const flagged = sources?.filter((s) => s.status === 'flagged') ?? [];

  const columns = useMemo<TableColumn<Row>[]>(
    () => [
      {
        key: 'id',
        header: 'Source',
        width: pixel(260),
        renderCell: (s) => (
          <VStack gap={0.5}>
            <Link weight="semibold" label={`Details for ${s.id}`} onClick={() => setDetailsId(s.id)}>
              {s.id}
            </Link>
            <Text type="supporting" color="secondary">
              {s.url.replace(/^https:\/\//, '')} · {s.branch}
            </Text>
          </VStack>
        ),
      },
      {
        key: 'kind',
        header: 'Kind',
        width: pixel(100),
        renderCell: (s) => <Token label={s.kind === 'github' ? 'GitHub' : 'Internal'} color={s.kind === 'github' ? 'purple' : 'teal'} size="sm" />,
      },
      { key: 'status', header: 'Status', width: pixel(130), renderCell: (s) => <StatusBadge status={s.status} /> },
      { key: 'skills', header: 'Skills', width: pixel(70), align: 'end', renderCell: (s) => String(s.skills.length) },
      {
        key: 'commit_at',
        header: 'Version',
        width: pixel(170),
        renderCell: (s) =>
          s.serving_sha ? (
            <VStack gap={0.5}>
              <span title={absoluteTime(s.commit_at)}>Committed {relativeTime(s.commit_at)}</span>
              <Text type="code" color="secondary">{shortSha(s.serving_sha)}</Text>
            </VStack>
          ) : (
            <Text type="body" color="secondary">Nothing served</Text>
          ),
      },
      {
        key: 'last_poll_at',
        header: 'Last checked',
        width: pixel(140),
        renderCell: (s) => (
          <VStack gap={0.5}>
            <span title={absoluteTime(s.last_poll_at)}>{relativeTime(s.last_poll_at)}</span>
            {s.last_error && <Badge variant="error" label="Check failed" />}
            {(s.invalid_skills?.length ?? 0) > 0 && <Badge variant="warning" label={`${s.invalid_skills!.length} broken`} />}
          </VStack>
        ),
      },
      {
        key: 'actions',
        header: 'Actions',
        width: pixel(320),
        renderCell: (s) => (
          <HStack gap={2} wrap="wrap">
            <Button size="sm" variant="secondary" label="Refresh" isLoading={busy.has(s.id)} onClick={() => void run(s.id, () => api.refreshSource(s.id))} />
            {s.status === 'flagged' && (
              <Button size="sm" variant="primary" label="Review" onClick={() => setApproving(s)} />
            )}
            {s.kind === 'github' && (s.status === 'scan_failed' || s.status === 'flagged') && (
              <Button size="sm" variant="secondary" label="Rescan" isDisabled={busy.has(s.id)} onClick={() => void run(s.id, () => api.rescan(s.id))} />
            )}
            <Button size="sm" variant="secondary" label="Edit" onClick={() => { setEditing(s); setFormOpen(true); }} />
            <Button size="sm" variant="secondary" label="Remove" onClick={() => setRemoving(s)} />
          </HStack>
        ),
      },
    ],
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [busy],
  );
  const sorted = useSortedRows((sources ?? []) as Row[], columns, sourceComparators);

  return (
    <VStack gap={4}>
      <HStack gap={3} wrap="wrap" vAlign="end" justify="between">
        <VStack gap={1}>
          <Heading level={1}>Sources</Heading>
          <Text type="body" color="secondary">
            Repositories skills come from. Internal ones are checked every 5 minutes, GitHub ones every 6 hours. Version is when the served commit was made; Last checked is when the repository was last looked at. Every new GitHub
            commit is scanned before its skills are served.
          </Text>
        </VStack>
        <HStack gap={2}>
          <Button variant="secondary" label="Refresh all" isLoading={refreshingAll} onClick={() => void refreshAll()} />
          <Button variant="primary" label="Add source" onClick={() => { setEditing(null); setFormOpen(true); }} />
        </HStack>
      </HStack>
      {flagged.length > 0 && (
        <Banner
          status="warning"
          title={`${flagged.length} source${flagged.length > 1 ? 's are' : ' is'} flagged`}
          description="Nothing from a flagged source is served. Review the findings, then approve the commit or leave it blocked."
        />
      )}
      <ErrorBanner error={error} onDismiss={() => setError(null)} />
      {!sources && !error && <Spinner label="Loading sources" />}
      {sources && sources.length === 0 && (
        <EmptyState title="No sources yet" description="Add a repository that has folders with a SKILL.md file." />
      )}
      {sources && sources.length > 0 && (narrow ? (
        <VStack gap={3}>
          <SortControl options={sortOptions(columns, sourceComparators)} sort={sorted.sort} onSortChange={sorted.setSort} />
          <CardList label="Sources" rows={sorted.rows} columns={columns} rowKey={(x) => x.id} inline={['kind', 'status']} />
        </VStack>
      ) : (
        <Table data={sorted.rows} columns={sorted.columns} plugins={{ sort: sorted.plugin }} idKey="id" density="compact" dividers="rows" verticalAlign="top" />
      ))}

      <SourceForm
        isOpen={formOpen}
        source={editing}
        onClose={() => setFormOpen(false)}
        onSaved={(s) => {
          setFormOpen(false);
          if (editing) replace(s);
          else setSources((cur) => [...(cur ?? []), s]);
        }}
      />

      <SourceDetails source={details} onClose={() => setDetailsId(null)} onOpenSkill={onOpenSkill} />

      <Dialog isOpen={approving !== null} onOpenChange={(o) => !o && setApproving(null)} purpose="required" width={640}>
        {approving && (
          <>
            <DialogHeader title={`Review ${approving.id}`} subtitle={`Commit ${shortSha(approving.head_sha)}`} />
            <VStack gap={4}>
              <Findings source={approving} />
              <Text type="body">
                Approving serves this exact commit. The next commit is scanned again.
              </Text>
              <HStack gap={2} hAlign="end">
                <Button variant="secondary" label="Keep blocked" onClick={() => setApproving(null)} />
                <Button
                  variant="primary"
                  label="Approve this commit"
                  isLoading={busy.has(approving.id)}
                  onClick={() => {
                    const s = approving;
                    void run(s.id, () => api.approve(s.id, s.head_sha)).then((ok) => ok && setApproving(null));
                  }}
                />
              </HStack>
            </VStack>
          </>
        )}
      </Dialog>

      <Dialog isOpen={removing !== null} onOpenChange={(o) => !o && setRemoving(null)} purpose="required" width={480}>
        {removing && (
          <>
            <DialogHeader title={`Remove ${removing.id}?`} />
            <VStack gap={4}>
              <Text type="body">
                Its {removing.skills.length} skills stop being served and their assignments are deleted. The repository itself is not
                touched.
              </Text>
              <HStack gap={2} hAlign="end">
                <Button variant="secondary" label="Cancel" onClick={() => setRemoving(null)} />
                <Button
                  variant="destructive"
                  label="Remove source"
                  isLoading={busy.has(removing.id)}
                  onClick={() => {
                    const s = removing;
                    void run(s.id, () => api.removeSource(s.id)).then((ok) => {
                      if (!ok) return;
                      setRemoving(null);
                      setSources((cur) => cur?.filter((x) => x.id !== s.id) ?? null);
                    });
                  }}
                />
              </HStack>
            </VStack>
          </>
        )}
      </Dialog>
    </VStack>
  );
}

function Findings({ source }: { source: Source }) {
  const results = source.scan?.results.filter((r) => r.verdict === 'flagged') ?? [];
  if (results.length === 0) {
    return (
      <Text type="body" color="secondary">
        No findings recorded.
      </Text>
    );
  }
  return (
    <VStack gap={3}>
      {results.map((r) => (
        <VStack gap={2} key={r.skill}>
          <Heading level={3}>{r.skill}</Heading>
          {r.findings.map((f, i) => (
            <VStack gap={1} key={i}>
              <HStack gap={2} wrap="wrap">
                <Token label={f.category} color="red" size="sm" />
                <Text type="code">{f.file}</Text>
              </HStack>
              <Text type="body">{f.explanation}</Text>
              <pre className="file-text">{f.evidence}</pre>
            </VStack>
          ))}
        </VStack>
      ))}
    </VStack>
  );
}

function SourceDetails({
  source,
  onClose,
  onOpenSkill,
}: {
  source: Source | null;
  onClose: () => void;
  onOpenSkill: (t: ReaderTarget) => void;
}) {
  return (
    <Drawer label={source ? `Source ${source.id}` : 'Source'} isOpen={source !== null} onOpenChange={(o) => !o && onClose()} side="end" width={640} padding={4}>
      {source && (
        <VStack gap={4}>
          <DrawerHeader title={source.id} onOpenChange={(o) => !o && onClose()} />
          <VStack gap={1}>
            <HStack gap={2} wrap="wrap" vAlign="center">
              <StatusBadge status={source.status} />
              <Text type="supporting" color="secondary">
                {statusInfo[source.status]?.help}
              </Text>
            </HStack>
          </VStack>
          <dl className="facts">
            <dt>Repository</dt>
            <dd>{source.url}</dd>
            <dt>Branch</dt>
            <dd>{source.branch}{source.subdir ? ` · folder ${source.subdir}` : ''}</dd>
            <dt>Read token</dt>
            <dd>{source.has_token ? 'Saved' : 'None'}</dd>
            <dt>Latest commit</dt>
            <dd><code>{shortSha(source.head_sha)}</code></dd>
            <dt>Serving</dt>
            <dd>{source.serving_sha ? <code>{shortSha(source.serving_sha)}</code> : 'Nothing'}</dd>
            <dt>Version committed</dt>
            <dd>{source.serving_sha ? absoluteTime(source.commit_at) : '—'}</dd>
            {source.approved_by && (
              <>
                <dt>Approved</dt>
                <dd>This commit was approved after it was flagged.</dd>
              </>
            )}
            <dt>Last checked</dt>
            <dd>{absoluteTime(source.last_poll_at)}</dd>
            <dt>Last new commit</dt>
            <dd>{absoluteTime(source.last_sync_at)}</dd>
            {source.scan && (
              <>
                <dt>Scan model</dt>
                <dd>{source.scan.model}</dd>
              </>
            )}
          </dl>
          {source.last_error && <Banner status="error" title="Last sync failed" description={source.last_error} />}
          {source.scan_error && <Banner status="error" title="Last scan failed" description={source.scan_error} />}
          {flaggedCount(source) > 0 && (
            <VStack gap={2}>
              <Heading level={3}>Findings</Heading>
              <Findings source={source} />
            </VStack>
          )}
          {(source.invalid_skills?.length ?? 0) > 0 && (
            <VStack gap={2}>
              <Banner
                status="warning"
                title={`${source.invalid_skills!.length} broken skill${source.invalid_skills!.length === 1 ? '' : 's'} not served`}
                description="The rest of this source is served normally. Fix these in the repository; they return on the next commit."
              />
              <ul className="skill-list">
                {source.invalid_skills!.map((inv) => (
                  <li key={inv.dir}>
                    <Text type="body" weight="semibold">
                      {inv.name || inv.dir}
                    </Text>
                    <Text type="code" color="secondary">
                      {inv.dir}
                    </Text>
                    {inv.problems.map((p) => (
                      <Text key={p} type="supporting" color="secondary">
                        {p}
                      </Text>
                    ))}
                  </li>
                ))}
              </ul>
            </VStack>
          )}
          <VStack gap={2}>
            <Heading level={3}>Skills ({source.skills.length})</Heading>
            {source.skills.length === 0 ? (
              <Text type="body" color="secondary">No skills found at this commit.</Text>
            ) : (
              <ul className="skill-list">
                {source.skills.map((sk) => (
                  <li key={sk.key}>
                    <Link
                      weight="semibold"
                      label={`Read ${sk.name}`}
                      onClick={() => onOpenSkill({ source: source.id, name: sk.name, description: sk.description })}
                    >
                      {sk.name}
                    </Link>
                    <Text type="supporting" color="secondary">
                      {sk.description}
                    </Text>
                  </li>
                ))}
              </ul>
            )}
          </VStack>
        </VStack>
      )}
    </Drawer>
  );
}
