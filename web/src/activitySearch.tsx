import { Icon } from '@astryxdesign/core/Icon';
import type { EnumItem, PowerSearchConfig, PowerSearchFilter } from '@astryxdesign/core/PowerSearch';
import type { ActivityPageQuery } from './api';

// Every action the server writes to the audit log (the Audit calls in
// internal/admin, internal/engine and internal/delivery), with the words
// Activity shows for it. actions.test.ts checks this against the Go source.
export const ACTIONS: readonly EnumItem[] = [
  { value: 'add_source', label: 'Source added' },
  { value: 'update_source', label: 'Source changed' },
  { value: 'remove_source', label: 'Source removed' },
  { value: 'refresh', label: 'Source checked' },
  { value: 'refresh_all', label: 'All sources checked' },
  { value: 'sync', label: 'New commit' },
  { value: 'scan', label: 'Commit scanned' },
  { value: 'rescan', label: 'Rescan requested' },
  { value: 'approve_commit', label: 'Commit approved' },
  { value: 'assign', label: 'Skills assigned' },
  { value: 'unassign', label: 'Skills unassigned' },
  { value: 'import_kit_packages', label: 'Kit packages imported' },
  { value: 'add_agent', label: 'Agent added' },
  { value: 'remove_agent', label: 'Agent removed' },
  { value: 'read skill', label: 'Skill read by an agent' },
];

// The bar offers only what GET /api/activity can do: text anywhere, one
// action, one principal. No "is not" or "any of": the server has none, and a
// filter the server cannot run would quietly show the wrong records.
export const activitySearch: PowerSearchConfig = {
  name: 'ActivitySearch',
  contentSearchFieldKey: 'q',
  fields: [
    {
      key: 'q',
      label: 'Text',
      description: 'Anywhere in the change: source, agent, skill or commit',
      icon: <Icon icon="search" size="sm" color="secondary" />,
      operators: [{ key: 'contains', label: 'contains', value: { type: 'string' } }],
      defaultOperator: 'contains',
    },
    {
      key: 'action',
      label: 'Action',
      description: 'What kind of change it was',
      icon: <Icon icon="wrench" size="sm" color="secondary" />,
      typeaheadAliases: ['kind', 'type', 'event'],
      operators: [{ key: 'is', label: 'is', value: { type: 'enum', values: ACTIONS } }],
      defaultOperator: 'is',
    },
    {
      key: 'principal',
      label: 'Who',
      description: 'Who made it, for example agent:felix or system',
      icon: <Icon icon="info" size="sm" color="secondary" />,
      typeaheadAliases: ['by', 'principal', 'agent', 'person'],
      operators: [{ key: 'is', label: 'is', value: { type: 'string' } }],
      defaultOperator: 'is',
    },
  ],
};

// The filter fields are request parameters; api.activityPage sends each one
// (covered by the Activity tests).
export type ActivityQuery = Pick<ActivityPageQuery, 'text' | 'action' | 'principal'>;

// activityQuery maps the bar's filters to the server's parameters. The server
// takes one value per parameter, so when a field has several tokens the
// newest wins and the rest are reported back as ignored.
export function activityQuery(filters: readonly PowerSearchFilter[]): { query: ActivityQuery; ignored: number } {
  const query: ActivityQuery = {};
  let ignored = 0;
  const set = (k: keyof ActivityQuery, v: string) => {
    if (!v.trim()) return;
    if (query[k] !== undefined) ignored++;
    query[k] = v.trim();
  };
  for (const f of filters) {
    const v = f.value.type === 'string' || f.value.type === 'enum' ? f.value.value : '';
    if (f.field === 'q') set('text', v);
    else if (f.field === 'action') set('action', v);
    else if (f.field === 'principal') set('principal', v);
  }
  return { query, ignored };
}
