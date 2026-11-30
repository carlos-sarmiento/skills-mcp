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
import { absoluteTime, orderAgents, relativeTime, splitAgent } from '../format';
import { ErrorBanner } from '../components/ErrorBanner';
import { clearHashParams, useHashParams } from '../routing';
import { useNarrow } from '../media';
import { CardList } from '../components/CardList';
import { byNumber, byText, byTime, SortControl, sortOptions, useSortedRows, type Comparators } from '../sorting';

type Row = Agent & Record<string, unknown>;

// Base agent IDs as the server accepts them (engine.go agentRe without the
// @profile suffix): up to 128 letters, digits, dots, dashes, underscores or
// colons. Profiles are added separately.
export const AGENT_ID = /^[A-Za-z0-9._:-]{1,128}$/;
// Ilekun profile names.
export const PROFILE = /^[a-z0-9][a-z0-9-]{0,31}$/;

// agentComparators sort every Agents column except Actions. Default order
// (no sort) is each agent followed by its profiles.
export const agentComparators: Comparators<Row> = {
  id: byText((a) => a.id),
  assigned: byNumber((a) => a.assigned.length),
  served: byNumber((a) => a.served.length),
  last_seen_at: byTime((a) => a.last_seen_at),
};

// sortedAgents lists each agent followed by its profiles.
export function sortedAgents(agents: Agent[]): Agent[] {
  const byId = new Map(agents.map((a) => [a.id, a]));
  return orderAgents(agents.map((a) => a.id)).map((id) => byId.get(id)!);
}

export function Agents() {
  const [agents, setAgents] = useState<Agent[] | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [adding, setAdding] = useState(false);
  const [newId, setNewId] = useState('');
  const [saving, setSaving] = useState(false);
  const [removing, setRemoving] = useState<Agent | null>(null);
  const [profileFor, setProfileFor] = useState<string | null>(null);
  const [newProfile, setNewProfile] = useState('');
  // Errors from a dialog's own action show inside that dialog; the page
  // banner behind a modal is hidden from view.
  const [dialogError, setDialogError] = useState<string | null>(null);

  const load = useCallback(() => {
    api.agents().then(setAgents).catch((e) => setError(errorMessage(e)));
  }, []);
  useEffect(load, [load]);

  // A deep link (#/agents?id=felix from a Status alert) marks that agent's
  // row and scrolls it into view.
  const narrow = useNarrow();
  const linkedId = useHashParams().get('id');
  const [highlight, setHighlight] = useState<string | null>(null);
  useEffect(() => {
    if (!linkedId || !agents) return;
    if (agents.some((a) => a.id === linkedId)) {
      setHighlight(linkedId);
      requestAnimationFrame(() => document.getElementById('agent-row-' + linkedId)?.scrollIntoView?.({ block: 'center' }));
    } else {
      setError(`Agent ${linkedId} no longer exists.`);
    }
    clearHashParams();
  }, [linkedId, agents]);

  const add = async () => {
    setSaving(true);
    setDialogError(null);
    try {
      await api.addAgent(newId.trim());
      setAdding(false);
      setNewId('');
      load();
    } catch (e) {
      setDialogError(errorMessage(e));
    } finally {
      setSaving(false);
    }
  };

  const addProfile = async (agent: string) => {
    setSaving(true);
    setDialogError(null);
    try {
      await api.addAgent(agent + '@' + newProfile.trim());
      setProfileFor(null);
      setNewProfile('');
      load();
    } catch (e) {
      setDialogError(errorMessage(e));
    } finally {
      setSaving(false);
    }
  };

  const remove = async (a: Agent) => {
    setSaving(true);
    setDialogError(null);
    try {
      await api.removeAgent(a.id);
      setRemoving(null);
      load();
    } catch (e) {
      setDialogError(errorMessage(e));
    } finally {
      setSaving(false);
    }
  };

  const columns = useMemo<TableColumn<Row>[]>(
    () => [
      {
        key: 'id',
        header: 'Agent',
        width: pixel(240),
        renderCell: (a) => {
          const { agent, profile } = splitAgent(a.id);
          const linked = a.id === highlight;
          const name = profile ? (
            <div className="profile-row">
              <Text type="body">
                <Text type="supporting" color="secondary">{agent}@</Text>
                {profile}
              </Text>
            </div>
          ) : (
            <Text type="body" weight="semibold">{agent}</Text>
          );
          return (
            <div id={'agent-row-' + a.id} className={linked ? 'linked-row' : undefined} aria-current={linked ? 'true' : undefined}>
              {name}
            </div>
          );
        },
      },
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
        width: pixel(220),
        renderCell: (a) => (
          <HStack gap={2}>
            {!splitAgent(a.id).profile && (
              <Button size="sm" variant="secondary" label={'Add profile to ' + a.id} onClick={() => setProfileFor(a.id)}>
                Add profile
              </Button>
            )}
            <Button size="sm" variant="secondary" label={'Remove ' + a.id} onClick={() => setRemoving(a)}>
              Remove
            </Button>
          </HStack>
        ),
      },
    ],
    [highlight],
  );
  const baseRows = useMemo(() => (agents ? (sortedAgents(agents) as Row[]) : []), [agents]);
  const sorted = useSortedRows(baseRows, columns, agentComparators);

  return (
    <VStack gap={4}>
      <HStack gap={3} wrap="wrap" vAlign="end" justify="between">
        <VStack gap={1}>
          <Heading level={1}>Agents</Heading>
          <Text type="body" color="secondary">
            Agents appear here the first time they connect through Ilekun. Add one by hand to assign skills before it connects. A
            profile (for example adrianne@doc-review) is listed under its agent and gets only the skills ticked for it; sessions
            using that Ilekun profile see those skills instead of the agent's own.
          </Text>
        </VStack>
        <Button variant="primary" label="Add agent" onClick={() => setAdding(true)} />
      </HStack>
      <ErrorBanner error={error} onDismiss={() => setError(null)} />
      {!agents && !error && <Spinner label="Loading agents" />}
      {agents && agents.length === 0 && <EmptyState title="No agents yet" description="No agent has connected and none was added." />}
      {agents && agents.length > 0 && (narrow ? (
        <VStack gap={3}>
          <SortControl options={sortOptions(columns, agentComparators)} sort={sorted.sort} onSortChange={sorted.setSort} />
          <CardList label="Agents" rows={sorted.rows} columns={columns} rowKey={(a) => a.id} />
        </VStack>
      ) : (
        <Table data={sorted.rows} columns={sorted.columns} plugins={{ sort: sorted.plugin }} idKey="id" density="compact" dividers="rows" />
      ))}

      <Dialog isOpen={adding} onOpenChange={(o) => { if (!o) { setAdding(false); setDialogError(null); } }} purpose="form" width={440}>
        <DialogHeader title="Add an agent" />
        <VStack gap={4}>
          <ErrorBanner title="Couldn’t add the agent" error={dialogError} />
          <TextInput
            label="Agent ID"
            value={newId}
            onChange={setNewId}
            description="The agent's Nebartva ID, for example felix."
            status={newId && !AGENT_ID.test(newId) ? { type: 'error', message: 'Use up to 128 letters, digits, dots, dashes, underscores or colons. Add profiles separately.' } : undefined}
            onEnter={() => AGENT_ID.test(newId) && void add()}
          />
          <HStack gap={2} hAlign="end">
            <Button variant="secondary" label="Cancel" onClick={() => { setAdding(false); setDialogError(null); }} />
            <Button variant="primary" label="Add agent" isLoading={saving} isDisabled={!AGENT_ID.test(newId)} onClick={() => void add()} />
          </HStack>
        </VStack>
      </Dialog>

      <Dialog isOpen={profileFor !== null} onOpenChange={(o) => { if (!o) { setProfileFor(null); setDialogError(null); } }} purpose="form" width={440}>
        <DialogHeader title={profileFor ? 'Add a profile to ' + profileFor : 'Add a profile'} />
        <VStack gap={4}>
          <ErrorBanner title="Couldn’t add the profile" error={dialogError} />
          <TextInput
            label="Profile name"
            value={newProfile}
            onChange={setNewProfile}
            description="The agent's Ilekun profile, for example doc-review."
            status={newProfile && !PROFILE.test(newProfile) ? { type: 'error', message: 'Use lowercase letters, digits or dashes.' } : undefined}
            onEnter={() => profileFor && PROFILE.test(newProfile) && void addProfile(profileFor)}
          />
          <HStack gap={2} hAlign="end">
            <Button variant="secondary" label="Cancel" onClick={() => { setProfileFor(null); setDialogError(null); }} />
            <Button
              variant="primary"
              label="Add profile"
              isLoading={saving}
              isDisabled={!PROFILE.test(newProfile)}
              onClick={() => profileFor && void addProfile(profileFor)}
            />
          </HStack>
        </VStack>
      </Dialog>

      <Dialog isOpen={removing !== null} onOpenChange={(o) => { if (!o) { setRemoving(null); setDialogError(null); } }} purpose="required" width={440}>
        {removing && (
          <>
            <DialogHeader title={`Remove ${removing.id}?`} />
            <VStack gap={4}>
              <ErrorBanner title="Couldn’t remove the agent" error={dialogError} />
              <Text type="body">
                Its {removing.assigned.length} assignments are deleted and it stops getting skills. If it connects again it comes back with
                none.
              </Text>
              <HStack gap={2} hAlign="end">
                <Button variant="secondary" label="Cancel" onClick={() => { setRemoving(null); setDialogError(null); }} />
                <Button variant="destructive" label="Remove agent" isLoading={saving} onClick={() => void remove(removing)} />
              </HStack>
            </VStack>
          </>
        )}
      </Dialog>
    </VStack>
  );
}
