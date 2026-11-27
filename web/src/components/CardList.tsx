import type { ReactNode } from 'react';
import type { TableColumn } from '@astryxdesign/core/Table';

// CardList renders table rows as stacked cards for phone widths, reusing each
// column's own renderCell so the wide and narrow layouts show the same things.
// The first column is the card title; columns listed in `inline` share one
// line under it; the rest get a labelled line each.
export function CardList<T extends Record<string, unknown>>({
  rows,
  columns,
  rowKey,
  inline = [],
  label,
}: {
  rows: T[];
  columns: TableColumn<T>[];
  rowKey: (r: T) => string;
  inline?: string[];
  label: string;
}) {
  const [title, ...rest] = columns;
  const cell = (c: TableColumn<T>, r: T): ReactNode => (c.renderCell ? c.renderCell(r) : String(r[c.key as string] ?? ''));
  const inl = rest.filter((c) => inline.includes(String(c.key)));
  const lines = rest.filter((c) => !inline.includes(String(c.key)));
  return (
    <ul className="card-list" aria-label={label}>
      {rows.map((r) => (
        <li key={rowKey(r)} className="card-row">
          <div className="card-title">{cell(title, r)}</div>
          {inl.length > 0 && <div className="card-inline">{inl.map((c) => <span key={String(c.key)}>{cell(c, r)}</span>)}</div>}
          {lines.map((c) => (
            <div key={String(c.key)} className={String(c.key) === 'actions' ? 'card-actions' : 'card-line'}>
              {String(c.key) !== 'actions' && <span className="card-label">{c.header}</span>}
              <div>{cell(c, r)}</div>
            </div>
          ))}
        </li>
      ))}
    </ul>
  );
}
