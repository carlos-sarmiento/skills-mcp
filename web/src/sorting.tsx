import { useMemo, useState } from 'react';
import { HStack } from '@astryxdesign/core/Layout';
import { Selector } from '@astryxdesign/core/Selector';
import { SegmentedControl, SegmentedControlItem } from '@astryxdesign/core/SegmentedControl';
import {
  useTableSortable,
  useTableSortableState,
  type TableColumn,
  type TablePlugin,
  type TableSortComparator,
  type TableSortState,
} from '@astryxdesign/core/Table';

// Every table in the console is sortable. Each screen
// gives one ascending comparator per sortable column; useSortedRows makes
// every column with a comparator sortable, sorts the rows, and returns the
// header plugin for wide screens and the same state for the phone control.

export type Comparators<T> = Record<string, TableSortComparator<T>>;

const collator = new Intl.Collator('en', { numeric: true, sensitivity: 'base' });

export const byText = <T,>(get: (r: T) => string): TableSortComparator<T> => (a, b) => collator.compare(get(a), get(b));
export const byNumber = <T,>(get: (r: T) => number): TableSortComparator<T> => (a, b) => get(a) - get(b);
// byTime orders by an RFC 3339 time; a missing or zero time sorts as oldest.
export const byTime = <T,>(get: (r: T) => string): TableSortComparator<T> => (a, b) => timeValue(get(a)) - timeValue(get(b));
// byFlag puts rows where the flag is false first, so descending puts the true ones first.
export const byFlag = <T,>(get: (r: T) => boolean): TableSortComparator<T> => (a, b) => Number(get(a)) - Number(get(b));

export function timeValue(s: string | undefined | null): number {
  if (!s) return -Infinity;
  const t = new Date(s).getTime();
  return Number.isNaN(t) || t <= 0 ? -Infinity : t;
}

export function useSortedRows<T extends Record<string, unknown>>(
  rows: T[],
  columns: TableColumn<T>[],
  comparators: Comparators<T>,
  defaultSort: TableSortState = [],
): { rows: T[]; columns: TableColumn<T>[]; plugin: TablePlugin<T>; sort: TableSortState; setSort: (s: TableSortState) => void } {
  // Sort state is held here so an entry whose column has gone (an agent
  // removed while Assignments is sorted by its column) is dropped: the table
  // and the phone Sort by control fall back to the default order instead of
  // keeping a choice that no longer exists.
  const [chosen, setChosen] = useState<TableSortState>(defaultSort);
  const sort = useMemo(() => liveSort(chosen, comparators), [chosen, comparators]);
  const st = useTableSortableState<T>({ data: rows, sort, onSortChange: setChosen, comparators, allowUnsortedState: true });
  const plugin = useTableSortable<T>(st.sortConfig);
  const sortableColumns = useMemo(
    () => columns.map((c) => (String(c.key) in comparators ? { ...c, sortable: true } : c)),
    [columns, comparators],
  );
  return { rows: st.sortedData, columns: sortableColumns, plugin, sort, setSort: setChosen };
}

// liveSort keeps only the sort entries whose column can still be sorted.
export function liveSort<T>(sort: TableSortState, comparators: Comparators<T>): TableSortState {
  const kept = sort.filter((e) => e.sortKey in comparators);
  return kept.length === sort.length ? sort : kept;
}

// SortControl is the phone-width stand-in for clickable headers: pick the
// column and the direction.
export function SortControl({
  options,
  sort,
  onSortChange,
}: {
  options: { value: string; label: string }[];
  sort: TableSortState;
  onSortChange: (s: TableSortState) => void;
}) {
  const current = sort[0];
  return (
    <HStack gap={2} align="end">
      <Selector
        label="Sort by"
        options={[{ value: '', label: 'Default order' }, ...options]}
        value={current?.sortKey ?? ''}
        onChange={(v) => onSortChange(v ? [{ sortKey: v, direction: current?.direction ?? 'ascending' }] : [])}
        size="sm"
      />
      {current && (
        <SegmentedControl
          label="Direction"
          size="sm"
          value={current.direction}
          onChange={(d) => onSortChange([{ sortKey: current.sortKey, direction: d === 'descending' ? 'descending' : 'ascending' }])}
        >
          <SegmentedControlItem value="ascending" label="Ascending" />
          <SegmentedControlItem value="descending" label="Descending" />
        </SegmentedControl>
      )}
    </HStack>
  );
}

// sortOptions lists the sortable columns with plain-text headers.
export function sortOptions<T extends Record<string, unknown>>(columns: TableColumn<T>[], comparators: Comparators<T>, labels: Record<string, string> = {}): { value: string; label: string }[] {
  return columns
    .filter((c) => String(c.key) in comparators)
    .map((c) => ({ value: String(c.key), label: labels[String(c.key)] ?? (typeof c.header === 'string' ? c.header : String(c.key)) }));
}
