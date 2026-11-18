import { useEffect, useMemo, useState } from 'react';
import { VStack, HStack } from '@astryxdesign/core/Layout';
import { Heading, Text } from '@astryxdesign/core/Text';
import { Table, pixel, type TableColumn } from '@astryxdesign/core/Table';
import { Button } from '@astryxdesign/core/Button';
import { EmptyState } from '@astryxdesign/core/EmptyState';
import { Spinner } from '@astryxdesign/core/Spinner';
import { api, errorMessage, type Activity as Entry } from '../api';
import { absoluteTime, principalLabel } from '../format';
import { ErrorBanner } from '../components/ErrorBanner';

type Row = Entry & Record<string, unknown>;

// detailText renders the JSON detail as "key: value" pairs.
export function detailText(detail: string): string {
  try {
    const obj = JSON.parse(detail) as Record<string, unknown>;
    return Object.entries(obj)
      .map(([k, v]) => `${k}: ${Array.isArray(v) ? v.join(', ') : typeof v === 'object' && v !== null ? JSON.stringify(v) : String(v)}`)
      .join(' · ');
  } catch {
    return detail;
  }
}

export function Activity({ selfSubject }: { selfSubject: string }) {
  const [entries, setEntries] = useState<Entry[] | null>(null);
  const [error, setError] = useState<string | null>(null);

  const load = () => {
    setError(null);
    api.activity(200).then(setEntries).catch((e) => setError(errorMessage(e)));
  };
  useEffect(load, []);

  const columns = useMemo<TableColumn<Row>[]>(
    () => [
      { key: 'at', header: 'When', width: pixel(150), renderCell: (e) => absoluteTime(e.at) },
      { key: 'principal', header: 'Who', width: pixel(140), renderCell: (e) => principalLabel(e.principal, selfSubject) },
      { key: 'action', header: 'What', width: pixel(170), renderCell: (e) => <Text type="code">{e.action}</Text> },
      { key: 'detail', header: 'Details', renderCell: (e) => <Text type="supporting">{detailText(e.detail)}</Text> },
    ],
    [selfSubject],
  );

  return (
    <VStack gap={4}>
      <HStack gap={3} wrap="wrap" vAlign="end" justify="between">
        <VStack gap={1}>
          <Heading level={1}>Activity</Heading>
          <Text type="body" color="secondary">Every change made here or through the admin MCP, newest first.</Text>
        </VStack>
        <Button variant="secondary" label="Reload" onClick={load} />
      </HStack>
      <ErrorBanner error={error} />
      {!entries && !error && <Spinner label="Loading activity" />}
      {entries && entries.length === 0 && <EmptyState title="Nothing yet" description="Changes show up here." />}
      {entries && entries.length > 0 && (
        <Table data={entries as Row[]} columns={columns} idKey={(e) => e.id} density="compact" dividers="rows" verticalAlign="top" />
      )}
    </VStack>
  );
}
