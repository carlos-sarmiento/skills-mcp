import { Icon } from '@astryxdesign/core/Icon';
import type { EnumItem, PowerSearchConfig, PowerSearchFilter, PowerSearchOperator } from '@astryxdesign/core/PowerSearch';
import type { Matrix, MatrixSkill } from './api';
import { statusInfo } from './format';

const setOps = (values: readonly EnumItem[]): PowerSearchOperator[] => [
  { key: 'is', label: 'is', value: { type: 'enum', values } },
  { key: 'not', label: 'is not', value: { type: 'enum', values } },
  { key: 'in', label: 'is any of', value: { type: 'enum_list', values } },
  { key: 'out', label: 'is none of', value: { type: 'enum_list', values } },
];
const items = (vs: Iterable<string>): EnumItem[] => [...new Set(vs)].filter(Boolean).sort().map((v) => ({ value: v, label: v }));

// skillSearch builds the Assignments filter bar from the matrix, so Source,
// Category, Tag and Assigned to offer the values that actually exist.
export function skillSearch(m: Matrix): PowerSearchConfig {
  return {
    name: 'SkillSearch',
    contentSearchFieldKey: 'q',
    fields: [
      {
        key: 'q', label: 'Text', description: 'Name, source, category, tag or description',
        icon: <Icon icon="search" size="sm" color="secondary" />,
        operators: [{ key: 'contains', label: 'contains', value: { type: 'string' } }], defaultOperator: 'contains',
      },
      { key: 'source', label: 'Source', description: 'Repository the skill comes from', icon: <Icon icon="upload" size="sm" color="secondary" />, typeaheadAliases: ['repo'], operators: setOps(items(m.skills.map((x) => x.source))), defaultOperator: 'is' },
      { key: 'category', label: 'Category', description: 'Category from the skill', icon: <Icon icon="viewColumns" size="sm" color="secondary" />, operators: setOps(items(m.skills.map((x) => x.category))), defaultOperator: 'is' },
      { key: 'tag', label: 'Tag', description: 'Tags from the skill', icon: <Icon icon="funnel" size="sm" color="secondary" />, typeaheadAliases: ['tags'], operators: setOps(items(m.skills.flatMap((x) => x.tags ?? []))), defaultOperator: 'is' },
      {
        key: 'status', label: 'Source status', description: 'Whether the source serves skills now', icon: <Icon icon="info" size="sm" color="secondary" />, typeaheadAliases: ['status', 'served', 'blocked', 'flagged'],
        operators: setOps(Object.entries(statusInfo).map(([value, i]) => ({ value, label: i.label }))), defaultOperator: 'is',
      },
      { key: 'agent', label: 'Assigned to', description: 'Agents or profiles that have the skill', icon: <Icon icon="check" size="sm" color="secondary" />, typeaheadAliases: ['agent', 'given to', 'assigned'], operators: setOps(items(m.agents)), defaultOperator: 'is' },
    ],
  };
}

const values = (f: PowerSearchFilter): string[] =>
  f.value.type === 'string' || f.value.type === 'enum' ? [f.value.value] : f.value.type === 'string_list' || f.value.type === 'enum_list' ? [...f.value.value] : [];

// actual returns a skill's values for a field; Assigned to reads the matrix.
function actual(field: string, s: MatrixSkill, m: Matrix): string[] {
  switch (field) {
    case 'source': return [s.source];
    case 'category': return s.category ? [s.category] : [];
    case 'tag': return s.tags ?? [];
    case 'status': return [s.status];
    case 'agent': return m.agents.filter((a) => (m.cells[a] ?? []).includes(s.key));
    default: return [];
  }
}

// matchSkill applies every token (they AND together). Set fields use
// is / is not / is any of / is none of; Text looks at name, source,
// description, category and tags.
export function matchSkill(s: MatrixSkill, m: Matrix, filters: readonly PowerSearchFilter[]): boolean {
  return filters.every((f) => {
    const vs = values(f).map((v) => v.toLowerCase());
    if (f.field === 'q') {
      const q = (vs[0] ?? '').trim();
      if (!q) return true;
      return [s.name, s.source, s.description, s.category, ...(s.tags ?? [])].some((x) => x.toLowerCase().includes(q));
    }
    const have = actual(f.field, s, m).map((x) => x.toLowerCase());
    const hit = vs.some((v) => have.includes(v));
    return f.operator === 'is' || f.operator === 'in' ? hit : !hit;
  });
}
