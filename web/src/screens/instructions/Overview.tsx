// One row per agent: for each of the four files, whether it is
// managed, how big it is against its limit, whether the agent is running on
// stale text, and how many of its own edits are waiting to be reviewed. This is
// the screen the owner reads first: it says which agent needs attention today
// without opening four tabs per agent.
import { useCallback, useEffect, useState } from 'react';
import { VStack, HStack } from '@astryxdesign/core/Layout';
import { Text } from '@astryxdesign/core/Text';
import { Badge } from '@astryxdesign/core/Badge';
import { Button } from '@astryxdesign/core/Button';
import { Card } from '@astryxdesign/core/Card';
import { EmptyState } from '@astryxdesign/core/EmptyState';
import { Spinner } from '@astryxdesign/core/Spinner';
import { Table, type TableColumn } from '@astryxdesign/core/Table';
import { instructionsApi, type Doc, type StatusRow } from '../../instructionsApi';
import { errorMessage } from '../../api';
import { ErrorBanner } from '../../components/ErrorBanner';
import { CardList } from '../../components/CardList';
import { useNarrow } from '../../media';
import { docLabel, sizeTone, unitLabel } from './shared';

const DOCS: Doc[] = ['agents', 'soul', 'identity', 'user'];

// byAgent groups the status rows, which come back one per (agent, doc), into
// one row per agent. An agent with no composition for a doc has no row there,
// which is what "never composed" looks like in the store.
export function byAgent(rows: StatusRow[]): { agent: string; docs: Partial<Record<Doc, StatusRow>> }[] {
  const m = new Map<string, Partial<Record<Doc, StatusRow>>>();
  for (const r of rows) {
    const e = m.get(r.agent) ?? {};
    e[r.doc] = r;
    m.set(r.agent, e);
  }
  return [...m.entries()]
    .sort((a, b) => a[0].localeCompare(b[0]))
    .map(([agent, docs]) => ({ agent, docs }));
}

export function AgentOverview({ selected, onPick }: { selected: string; onPick: (agent: string) => void }) {
  const [rows, setRows] = useState<StatusRow[] | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [attempt, setAttempt] = useState(0);
  const narrow = useNarrow();

  const load = useCallback(() => {
    setRows(null);
    setError(null);
    instructionsApi.status(200).then((p) => setRows(p.items), (e) => setError(errorMessage(e)));
  }, []);
  useEffect(load, [load, attempt]);

  if (error) return <ErrorBanner error={error} onDismiss={() => setError(null)} onRetry={() => setAttempt((n) => n + 1)} />;
  if (!rows) return <Spinner label="Loading agent status" />;
  if (rows.length === 0) {
    return (
      <EmptyState title="No composed files yet"
        description="Nothing has been composed for any agent. Add a block to an agent's file to start, or import an existing file." />
    );
  }
  const agents = byAgent(rows);

  const chips = (a: { agent: string; docs: Partial<Record<Doc, StatusRow>> }) => (
    <HStack gap={2} wrap="wrap">
      {DOCS.map((d) => {
        const r = a.docs[d];
        if (!r) return <Badge key={d} variant="neutral" label={docLabel(d) + ': not composed'} />;
        const tone = sizeTone(r.size, r.warn, r.limit);
        const waiting = r.unreviewed > 0;
        return (
          <Badge key={d}
            variant={waiting ? 'warning' : tone === 'error' ? 'error' : r.stale ? 'warning' : r.managed ? 'success' : 'neutral'}
            label={docLabel(d) + ' · ' + r.size.toLocaleString('en-US') + '/' + r.limit.toLocaleString('en-US') + ' ' + unitLabel(r.unit)
              + (r.managed ? '' : ' · unmanaged')
              + (r.stale ? ' · stale' : '')
              + (waiting ? ' · ' + r.unreviewed + ' to review' : '')} />
        );
      })}
    </HStack>
  );

  const columns: TableColumn<{ agent: string; docs: Partial<Record<Doc, StatusRow>> } & Record<string, unknown>>[] = [
    { key: 'agent', header: 'Agent', renderCell: (r) => <Text weight="semibold">{r.agent}</Text> },
    { key: 'docs', header: 'Files', renderCell: (r) => chips(r as { agent: string; docs: Partial<Record<Doc, StatusRow>> }) },
    {
      key: 'open', header: '', renderCell: (r) => (
        <Button label={'Edit ' + r.agent} size="sm" variant={r.agent === selected ? 'primary' : 'secondary'}
          onClick={() => onPick(String(r.agent))} />
      ),
    },
  ];

  return (
    <Card padding={4}>
      <VStack gap={2}>
        <Text weight="semibold">Agents</Text>
        <Text type="supporting" color="secondary">
          Size is against each file's own limit. &ldquo;stale&rdquo; means the agent is still running on
          text it has not read since; &ldquo;to review&rdquo; counts its own edits nobody has accepted.
        </Text>
        {narrow ? (
          <CardList rows={agents as never[]} columns={columns as never} rowKey={(r) => (r as { agent: string }).agent}
            label="Agents and their composed files" />
        ) : (
          <Table data={agents as never} columns={columns as never} idKey="agent" density="compact" />
        )}
      </VStack>
    </Card>
  );
}
