import { useCallback, useEffect, useMemo, useState } from 'react';
import { VStack, HStack } from '@astryxdesign/core/Layout';
import { Heading, Text } from '@astryxdesign/core/Text';
import { Table, pixel, type TableColumn } from '@astryxdesign/core/Table';
import { Button } from '@astryxdesign/core/Button';
import { TextInput } from '@astryxdesign/core/TextInput';
import { Dialog, DialogHeader } from '@astryxdesign/core/Dialog';
import { EmptyState } from '@astryxdesign/core/EmptyState';
import { Spinner } from '@astryxdesign/core/Spinner';
import { Badge } from '@astryxdesign/core/Badge';
import { api, errorMessage, type Agent } from '../api';
import { absoluteTime, relativeTime } from '../format';
import { ErrorBanner } from '../components/ErrorBanner';

type Row = Agent & Record<string, unknown>;

export const AGENT_ID = /^[a-z0-9][a-z0-9._-]{0,63}$/;

export function Agents() {
  const [agents, setAgents] = useState<Agent[] | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [adding, setAdding] = useState(false);
  const [newId, setNewId] = useState('');
  const [saving, setSaving] = useState(false);
  const [removing, setRemoving] = useState<Agent | null>(null);

  const load = useCallback(() => {
    api.agents().then(setAgents).catch((e) => setError(errorMessage(e)));
  }, []);
  useEffect(load, [load]);

  const add = async () => {
    setSaving(true);
    setError(null);
    try {
      await api.addAgent(newId.trim());
      setAdding(false);
      setNewId('');
      load();
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setSaving(false);
    }
  };

  const remove = async (a: Agent) => {
    setSaving(true);
    setError(null);
    try {
      await api.removeAgent(a.id);
      setRemoving(null);
      load();
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setSaving(false);
    }
  };

  const columns = useMemo<TableColumn<Row>[]>(
    () => [
      { key: 'id', header: 'Agent', width: pixel(180), renderCell: (a) => <Text type="body" weight="semibold">{a.id}</Text> },
      { key: 'assigned', header: 'Assigned', width: pixel(100), align: 'end', renderCell: (a) => String(a.assigned.length) },
      {
        key: 'served',
        header: 'Served now',
        width: pixel(120),
        align: 'end',
        renderCell: (a) =>
          a.served.length < a.assigned.length ? (
            <Badge variant="warning" label={`${a.served.length} of ${a.assigned.length}`} />
          ) : (
            String(a.served.length)
          ),
      },
      {
        key: 'last_seen_at',
        header: 'Last connected',
        width: pixel(160),
        renderCell: (a) => <span title={absoluteTime(a.last_seen_at)}>{relativeTime(a.last_seen_at)}</span>,
      },
      {
        key: 'actions',
        header: 'Actions',
        width: pixel(120),
        renderCell: (a) => <Button size="sm" variant="secondary" label="Remove" onClick={() => setRemoving(a)} />,
      },
    ],
    [],
  );

  return (
    <VStack gap={4}>
      <HStack gap={3} wrap="wrap" vAlign="end" justify="between">
        <VStack gap={1}>
          <Heading level={1}>Agents</Heading>
          <Text type="body" color="secondary">
            Agents appear here the first time they connect through Ilekun. Add one by hand to assign skills before it connects.
          </Text>
        </VStack>
        <Button variant="primary" label="Add agent" onClick={() => setAdding(true)} />
      </HStack>
      <ErrorBanner error={error} onDismiss={() => setError(null)} />
      {!agents && !error && <Spinner label="Loading agents" />}
      {agents && agents.length === 0 && <EmptyState title="No agents yet" description="No agent has connected and none was added." />}
      {agents && agents.length > 0 && <Table data={agents as Row[]} columns={columns} idKey="id" density="compact" dividers="rows" />}

      <Dialog isOpen={adding} onOpenChange={(o) => !o && setAdding(false)} purpose="form" width={440}>
        <DialogHeader title="Add an agent" />
        <VStack gap={4}>
          <TextInput
            label="Agent ID"
            value={newId}
            onChange={setNewId}
            description="The agent's Nebartva ID, for example felix."
            status={newId && !AGENT_ID.test(newId) ? { type: 'error', message: 'Use lowercase letters, digits, dots, dashes or underscores.' } : undefined}
            onEnter={() => AGENT_ID.test(newId) && void add()}
          />
          <HStack gap={2} hAlign="end">
            <Button variant="secondary" label="Cancel" onClick={() => setAdding(false)} />
            <Button variant="primary" label="Add agent" isLoading={saving} isDisabled={!AGENT_ID.test(newId)} onClick={() => void add()} />
          </HStack>
        </VStack>
      </Dialog>

      <Dialog isOpen={removing !== null} onOpenChange={(o) => !o && setRemoving(null)} purpose="required" width={440}>
        {removing && (
          <>
            <DialogHeader title={`Remove ${removing.id}?`} />
            <VStack gap={4}>
              <Text type="body">
                Its {removing.assigned.length} assignments are deleted and it stops getting skills. If it connects again it comes back with
                none.
              </Text>
              <HStack gap={2} hAlign="end">
                <Button variant="secondary" label="Cancel" onClick={() => setRemoving(null)} />
                <Button variant="primary" label="Remove agent" isLoading={saving} onClick={() => void remove(removing)} />
              </HStack>
            </VStack>
          </>
        )}
      </Dialog>
    </VStack>
  );
}
