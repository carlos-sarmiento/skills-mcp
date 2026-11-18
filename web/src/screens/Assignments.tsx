import { useCallback, useEffect, useMemo, useState } from 'react';
import { VStack, HStack } from '@astryxdesign/core/Layout';
import { Heading, Text } from '@astryxdesign/core/Text';
import { Table, pixel, type TableColumn } from '@astryxdesign/core/Table';
import { CheckboxInput } from '@astryxdesign/core/CheckboxInput';
import { Switch } from '@astryxdesign/core/Switch';
import { TextInput } from '@astryxdesign/core/TextInput';
import { Link } from '@astryxdesign/core/Link';
import { EmptyState } from '@astryxdesign/core/EmptyState';
import { Spinner } from '@astryxdesign/core/Spinner';
import { api, errorMessage, type Matrix, type MatrixSkill } from '../api';
import { StatusBadge } from '../components/StatusBadge';
import { ErrorBanner } from '../components/ErrorBanner';
import type { ReaderTarget } from '../components/SkillReader';

type Row = MatrixSkill & Record<string, unknown>;

// toggled returns the matrix with one cell flipped, for an optimistic update.
export function toggled(m: Matrix, agent: string, key: string, on: boolean): Matrix {
  const cur = new Set(m.cells[agent] ?? []);
  if (on) cur.add(key);
  else cur.delete(key);
  return { ...m, cells: { ...m.cells, [agent]: [...cur] } };
}

// sortSkills puts skills that can be served first, then orders by key.
export function sortSkills(skills: MatrixSkill[]): MatrixSkill[] {
  return [...skills].sort((a, b) => Number(b.serving) - Number(a.serving) || a.key.localeCompare(b.key));
}

export function filterSkills(skills: MatrixSkill[], query: string): MatrixSkill[] {
  const q = query.trim().toLowerCase();
  if (!q) return sortSkills(skills);
  return sortSkills(skills).filter(
    (s) => s.name.toLowerCase().includes(q) || s.source.toLowerCase().includes(q) || s.description.toLowerCase().includes(q),
  );
}

export function Assignments({ onOpenSkill }: { onOpenSkill: (t: ReaderTarget) => void }) {
  const [matrix, setMatrix] = useState<Matrix | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [query, setQuery] = useState('');
  const [pending, setPending] = useState<Set<string>>(new Set());

  const load = useCallback(() => {
    api
      .matrix()
      .then((m) => {
        setMatrix(m);
      })
      .catch((e) => setError(errorMessage(e)));
  }, []);

  useEffect(load, [load]);

  const setCell = async (agent: string, key: string, on: boolean) => {
    if (!matrix) return;
    const id = agent + '\u0000' + key;
    setPending((p) => new Set(p).add(id));
    setMatrix(toggled(matrix, agent, key, on));
    setError(null);
    try {
      if (on) await api.assign(agent, [key]);
      else await api.unassign(agent, [key]);
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setPending((p) => {
        const n = new Set(p);
        n.delete(id);
        return n;
      });
      load();
    }
  };

  const setHidden = async (s: MatrixSkill, hidden: boolean) => {
    setError(null);
    try {
      await api.setHidden(s.source, s.name, hidden);
    } catch (e) {
      setError(errorMessage(e));
    }
    load();
  };

  const rows = useMemo(() => (matrix ? (filterSkills(matrix.skills, query) as Row[]) : []), [matrix, query]);

  const columns = useMemo<TableColumn<Row>[]>(() => {
    if (!matrix) return [];
    const cols: TableColumn<Row>[] = [
      {
        key: 'name',
        header: 'Skill',
        width: pixel(420),
        renderCell: (s) => (
          <VStack gap={0.5}>
            <Link
              weight="semibold"
              label={`Read ${s.name}`}
              onClick={() => onOpenSkill({ source: s.source, name: s.name, description: s.description })}
            >
              {s.name}
            </Link>
            <Text type="supporting" color="secondary" maxLines={1}>
              {s.source} · {s.description}
            </Text>
          </VStack>
        ),
      },
      {
        key: 'status',
        header: 'Source',
        width: pixel(130),
        renderCell: (s) => <StatusBadge status={s.status} />,
      },
      {
        key: 'hidden',
        header: 'Hidden',
        width: pixel(90),
        renderCell: (s) => (
          <Switch
            label={`Hide ${s.name}`}
            isLabelHidden
            value={s.hidden}
            onChange={(v) => void setHidden(s, v)}
          />
        ),
      },
    ];
    for (const agent of matrix.agents) {
      const assigned = new Set(matrix.cells[agent] ?? []);
      cols.push({
        key: 'agent:' + agent,
        header: agent,
        width: pixel(90),
        align: 'center',
        renderCell: (s) => (
          <CheckboxInput
            label={`Give ${s.name} to ${agent}`}
            isLabelHidden
            value={assigned.has(s.key)}
            isDisabled={pending.has(agent + '\u0000' + s.key)}
            onChange={(on) => void setCell(agent, s.key, on)}
          />
        ),
      });
    }
    return cols;
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [matrix, pending]);

  return (
    <VStack gap={4}>
      <HStack gap={3} wrap="wrap" vAlign="end">
        <VStack gap={1}>
          <Heading level={1}>Assignments</Heading>
          <Text type="body" color="secondary">
            Tick a box to give a skill to an agent. Agents see the change right away. Hidden skills and skills from a source that
            serves nothing are not given to anyone.
          </Text>
        </VStack>
      </HStack>
      <ErrorBanner error={error} onDismiss={() => setError(null)} />
      {!matrix && !error && <Spinner label="Loading assignments" />}
      {matrix && (
        <>
          <TextInput label="Find a skill" value={query} onChange={setQuery} hasClear placeholder="Name, source or description" />
          {matrix.agents.length === 0 ? (
            <EmptyState
              title="No agents yet"
              description="Add an agent on the Agents page, or import the kit's packages through the admin MCP."
            />
          ) : rows.length === 0 ? (
            <EmptyState title="No skills" description={query ? 'No skill matches that search.' : 'Add a source to find skills.'} />
          ) : (
            <Table data={rows} columns={columns} idKey="key" density="compact" dividers="rows" hasHover />
          )}
        </>
      )}
    </VStack>
  );
}
