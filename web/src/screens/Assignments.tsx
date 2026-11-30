import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { VStack, HStack } from '@astryxdesign/core/Layout';
import { Heading, Text } from '@astryxdesign/core/Text';
import { Table, pixel, type TableColumn } from '@astryxdesign/core/Table';
import { CheckboxInput } from '@astryxdesign/core/CheckboxInput';
import { Collapsible } from '@astryxdesign/core/Collapsible';
import { Token } from '@astryxdesign/core/Token';
import { PowerSearch, type PowerSearchFilter } from '@astryxdesign/core/PowerSearch';
import { matchSkill, skillSearch } from '../skillSearch';
import { Link } from '@astryxdesign/core/Link';
import { EmptyState } from '@astryxdesign/core/EmptyState';
import { Spinner } from '@astryxdesign/core/Spinner';
import { api, errorMessage, type Matrix, type MatrixSkill } from '../api';
import { StatusBadge } from '../components/StatusBadge';
import { orderAgents, pillColor, prettyLabel, splitAgent } from '../format';
import { ErrorBanner } from '../components/ErrorBanner';
import type { ReaderTarget } from '../components/SkillReader';
import { useNarrow } from '../media';
import { byFlag, byText, SortControl, sortOptions, useSortedRows, type Comparators } from '../sorting';

type Row = MatrixSkill & Record<string, unknown>;

// skillComparators sort every Assignments column: the skill's own fields, and
// each agent or profile column by whether the skill is ticked for it
// (descending puts ticked skills first). Default order is sortSkills.
export function skillComparators(m: Matrix | null): Comparators<Row> {
  const out: Comparators<Row> = {
    name: byText((s) => s.name),
    source: byText((s) => s.source),
    category: byText((s) => s.category ?? ''),
    tags: byText((s) => (s.tags ?? []).join(', ')),
  };
  for (const agent of m?.agents ?? []) {
    const ticked = new Set(m!.cells[agent] ?? []);
    out['agent:' + agent] = byFlag((s) => ticked.has(s.key));
  }
  return out;
}

// toggled returns the matrix with one cell flipped, for an optimistic update.
export function toggled(m: Matrix, agent: string, key: string, on: boolean): Matrix {
  const cur = new Set(m.cells[agent] ?? []);
  if (on) cur.add(key);
  else cur.delete(key);
  return { ...m, cells: { ...m.cells, [agent]: [...cur] } };
}

// notServedNote explains why a skill is not served yet, by its source's
// status: a flagged or failed scan needs a person, while a source that is
// still syncing or being scanned will serve on its own.
export function notServedNote(s: Pick<MatrixSkill, 'source' | 'status'>): string {
  switch (s.status) {
    case 'flagged':
      return `Not served: ${s.source} is flagged. A ticked box takes effect once its commit is approved.`;
    case 'scan_failed':
      return `Not served: the scan of ${s.source} failed. A ticked box takes effect once a rescan passes.`;
    case 'scan_pending':
      return `Not served yet: ${s.source} is being scanned. A ticked box takes effect when the scan passes.`;
    case 'never_synced':
      return `Not served yet: ${s.source} has not been checked. A ticked box takes effect after its first check.`;
    default:
      return `Not served: ${s.source} serves nothing right now.`;
  }
}

// sortSkills puts skills that can be served first, then orders by key.
export function sortSkills(skills: MatrixSkill[]): MatrixSkill[] {
  return [...skills].sort((a, b) => Number(b.serving) - Number(a.serving) || a.key.localeCompare(b.key));
}

export function Assignments({ onOpenSkill }: { onOpenSkill: (t: ReaderTarget) => void }) {
  const [matrix, setMatrix] = useState<Matrix | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [filters, setFilters] = useState<readonly PowerSearchFilter[]>([]);
  const [pending, setPending] = useState<Set<string>>(new Set());

  // Only the newest matrix read may land: a slow read started before a later
  // toggle would otherwise overwrite that toggle on screen.
  const seq = useRef(0);
  const inflight = useRef(0);
  const load = useCallback(() => {
    const mine = ++seq.current;
    api
      .matrix()
      .then((m) => {
        if (mine === seq.current && inflight.current === 0) setMatrix(m);
      })
      .catch((e) => {
        if (mine === seq.current) setError(errorMessage(e));
      });
  }, []);

  useEffect(load, [load]);

  const setCell = async (agent: string, key: string, on: boolean) => {
    if (!matrix) return;
    const id = agent + '\u0000' + key;
    setPending((p) => new Set(p).add(id));
    setMatrix((m) => (m ? toggled(m, agent, key, on) : m));
    setError(null);
    inflight.current++;
    seq.current++; // any read already in flight predates this change
    try {
      if (on) await api.assign(agent, [key]);
      else await api.unassign(agent, [key]);
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      inflight.current--;
      setPending((p) => {
        const n = new Set(p);
        n.delete(id);
        return n;
      });
      load();
    }
  };

  const narrow = useNarrow();
  const config = useMemo(() => (matrix ? skillSearch(matrix) : null), [matrix]);
  const rows = useMemo(
    () => (matrix ? (sortSkills(matrix.skills).filter((x) => matchSkill(x, matrix, filters)) as Row[]) : []),
    [matrix, filters],
  );

  const columns = useMemo<TableColumn<Row>[]>(() => {
    if (!matrix) return [];
    // Hide metadata columns that no skill fills; they would only push the
    // agent columns off screen.
    const hasCategory = matrix.skills.some((s) => s.category);
    const hasTags = matrix.skills.some((s) => (s.tags ?? []).length > 0);
    const cols: TableColumn<Row>[] = [
      {
        key: 'name',
        header: 'Skill',
        width: pixel(240),
        renderCell: (s) => (
          <div className="skill-cell">
            <Collapsible
              defaultIsOpen={false}
              chevronPosition="start"
              trigger={
                <span className="skill-name" title={s.name}>
                  {s.name}
                </span>
              }
            >
              <VStack gap={1}>
                <Text type="supporting" color="secondary">
                  {s.description}
                </Text>
                {!s.serving && !narrow && (
                  <Text type="supporting" color="secondary">
                    {notServedNote(s)}
                  </Text>
                )}
                <Link label={'Read ' + s.name} onClick={() => onOpenSkill({ source: s.source, name: s.name, description: s.description })}>
                  Read skill
                </Link>
              </VStack>
            </Collapsible>
          </div>
        ),
      },
      {
        key: 'source',
        header: 'Source',
        width: pixel(150),
        renderCell: (s) => (s.status === 'serving' ? <Text type="body">{s.source}</Text> : (
          <HStack gap={1} vAlign="center">
            <Text type="body">{s.source}</Text>
            <StatusBadge status={s.status} />
          </HStack>
        )),
      },
      ...(!hasCategory ? [] : [{
        key: 'category',
        header: 'Category',
        width: pixel(190),
        renderCell: (s: Row) => (s.category ? <Token size="sm" color={pillColor(s.category)} label={prettyLabel(s.category)} /> : null),
      } satisfies TableColumn<Row>]),
      ...(!hasTags ? [] : [{
        key: 'tags',
        header: 'Tags',
        width: pixel(170),
        renderCell: (s: Row) => (
          <HStack gap={1} wrap="wrap">
            {(s.tags ?? []).map((t) => (
              <Token key={t} size="sm" color={pillColor(t)} label={t} />
            ))}
          </HStack>
        ),
      } satisfies TableColumn<Row>]),
    ];
    for (const agent of orderAgents(matrix.agents)) {
      const assigned = new Set(matrix.cells[agent] ?? []);
      cols.push({
        key: 'agent:' + agent,
        header: <AgentHeader id={agent} />,
        width: pixel(96),
        align: 'center',
        renderCell: (s) => (
          <CheckboxInput
            label={s.serving ? `Give ${s.name} to ${agent}` : `Give ${s.name} to ${agent} once ${s.source} is served`}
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
  }, [matrix, pending, narrow]);
  const comparators = useMemo(() => skillComparators(matrix), [matrix]);
  const sorted = useSortedRows(rows, columns, comparators);

  return (
    <VStack gap={4}>
      <HStack gap={3} wrap="wrap" vAlign="end">
        <VStack gap={1}>
          <Heading level={1}>Assignments</Heading>
          <Text type="body" color="secondary">
            Tick a box to give a skill to an agent or one of its profiles. Agents see the change right away. Skills from a source
            that serves nothing (flagged or not scanned yet) are not given to anyone.
          </Text>
        </VStack>
      </HStack>
      <ErrorBanner error={error} onDismiss={() => setError(null)} />
      {!matrix && !error && <Spinner label="Loading assignments" />}
      {matrix && (
        <>
          {config && (
            <PowerSearch
              config={config}
              filters={filters}
              onChange={setFilters}
              label="Find skills"
              placeholder="Search skills, or filter by source, category, tag, status or agent"
              startIcon="search"
              hasClear
              resultCount={filters.length > 0 ? `${rows.length} of ${matrix!.skills.length} skills` : undefined}
            />
          )}
          {matrix.agents.length === 0 ? (
            <EmptyState
              title="No agents yet"
              description="Add an agent on the Agents page, or import the kit's packages through the admin MCP."
            />
          ) : rows.length === 0 ? (
            <EmptyState title="No skills" description={filters.length > 0 ? 'No skill matches these filters.' : 'Add a source to find skills.'} />
          ) : (
            narrow ? (
              <VStack gap={3}>
              <SortControl
                options={sortOptions(columns, comparators, Object.fromEntries(matrix.agents.map((a) => ['agent:' + a, 'Ticked for ' + a])))}
                sort={sorted.sort}
                onSortChange={sorted.setSort}
              />
              <ul className="card-list" aria-label="Skills">
                {sorted.rows.map((s) => (
                  <li key={s.key} className="card-row">
                    <div className="card-title">{columns[0].renderCell!(s)}</div>
                    <div className="card-inline">
                      <span>{s.source}</span>
                      {s.status !== 'serving' && <StatusBadge status={s.status} />}
                    </div>
                    {!s.serving && (
                      <Text type="supporting" color="secondary">
                        {notServedNote(s)}
                      </Text>
                    )}
                    <div className="assign-grid">
                      {orderAgents(matrix.agents).map((agent) => (
                        <CheckboxInput
                          key={agent}
                          label={agent}
                          value={(matrix.cells[agent] ?? []).includes(s.key)}
                          isDisabled={pending.has(agent + '\u0000' + s.key)}
                          onChange={(on) => void setCell(agent, s.key, on)}
                        />
                      ))}
                    </div>
                  </li>
                ))}
              </ul>
              </VStack>
            ) : (
              <Table data={sorted.rows} columns={sorted.columns} plugins={{ sort: sorted.plugin }} idKey="key" density="compact" dividers="rows" hasHover />
            )
          )}
        </>
      )}
    </VStack>
  );
}

// AgentHeader shows a profile column as "doc-review" under its agent, so it
// reads as part of that agent.
function AgentHeader({ id }: { id: string }) {
  const { agent, profile } = splitAgent(id);
  if (!profile) return <span className="agent-head" title={id}>{agent}</span>;
  return (
    <span className="agent-head agent-head-profile" title={id}>
      <Text type="supporting" color="secondary">{agent}@</Text>
      <span>{profile}</span>
    </span>
  );
}
