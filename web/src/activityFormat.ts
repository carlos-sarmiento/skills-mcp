import type { Activity } from './api';

// One presentation for audit events, shared by Status and Activity. The raw
// action stays available to callers (and in the Activity table) for searching.

type Detail = Record<string, unknown>;

function parse(detail: string): Detail {
  try {
    const v = JSON.parse(detail) as unknown;
    return v && typeof v === 'object' && !Array.isArray(v) ? (v as Detail) : {};
  } catch {
    return {};
  }
}

const str = (v: unknown) => (typeof v === 'string' ? v : v === undefined || v === null ? '' : String(v));
const short = (sha: unknown) => str(sha).slice(0, 7);
const plural = (n: number, word: string) => `${n} ${word}${n === 1 ? '' : 's'}`;

function skillsPhrase(v: unknown): string {
  if (!Array.isArray(v)) return 'skills';
  if (v.length === 1) return str(v[0]);
  return plural(v.length, 'skill');
}

// eventSummary turns one audit entry into a short sentence, e.g.
// "Assigned 3 skills to felix". Unknown actions fall back to readable words.
export function eventSummary(a: Pick<Activity, 'action' | 'detail'>): string {
  const d = parse(a.detail);
  const source = str(d.source || d.id);
  switch (a.action) {
    case 'add_source':
      return `Added source ${source}`;
    case 'update_source':
      return `Changed source ${source}`;
    case 'remove_source':
      return `Removed source ${source}`;
    case 'refresh':
      return `Checked ${source} for new commits`;
    case 'refresh_all':
      return typeof d.sources === 'number' ? `Checked all ${plural(d.sources, 'source')}` : 'Checked all sources';
    case 'sync':
      return `New commit ${short(d.commit)} on ${source}`;
    case 'scan':
      return d.verdict === 'flagged' ? `Scan flagged ${source} ${short(d.commit)}` : `Scanned ${source} ${short(d.commit)}`;
    case 'approve_commit':
      return `Approved ${source} ${short(d.commit)}`;
    case 'rescan':
      return `Asked to rescan ${source}`;
    case 'assign':
      return `Assigned ${skillsPhrase(d.skills)} to ${str(d.agent)}`;
    case 'unassign':
      return `Unassigned ${skillsPhrase(d.skills)} from ${str(d.agent)}`;
    case 'add_agent':
      return `Added agent ${str(d.agent)}`;
    case 'remove_agent':
      return `Removed agent ${str(d.agent)}`;
    case 'read skill':
      return d.path ? `Read ${str(d.path)} of ${str(d.skill)}` : `Read ${str(d.skill)}`;
    case 'import_kit_packages':
      return typeof d.agents === 'number' ? `Imported kit packages for ${plural(d.agents, 'agent')}` : 'Imported kit packages';
    default: {
      const words = a.action.replace(/_/g, ' ');
      return words.charAt(0).toUpperCase() + words.slice(1);
    }
  }
}
