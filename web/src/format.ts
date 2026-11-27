import type { SourceStatus } from './api';

export type Tone = 'success' | 'warning' | 'error' | 'neutral' | 'info';

export const statusInfo: Record<SourceStatus, { label: string; tone: Tone; help: string }> = {
  serving: { label: 'Serving', tone: 'success', help: 'Agents get this source’s skills.' },
  never_synced: { label: 'Not synced', tone: 'neutral', help: 'The first sync has not finished.' },
  scan_pending: { label: 'Scan pending', tone: 'warning', help: 'Waiting for the safety scan. Nothing is served.' },
  scan_failed: { label: 'Scan failed', tone: 'error', help: 'The safety scan failed. Nothing is served until it passes.' },
  flagged: { label: 'Flagged', tone: 'error', help: 'The safety scan flagged this commit. Nothing is served until you approve it.' },
};

const ZERO = '0001-01-01T00:00:00Z';

export function isNever(at: string | undefined): boolean {
  return !at || at === ZERO || at.startsWith('0001-01-01');
}

export function relativeTime(at: string | undefined, now: Date = new Date()): string {
  if (isNever(at)) return 'never';
  const t = new Date(at as string);
  if (Number.isNaN(t.getTime())) return 'unknown';
  const secs = Math.round((now.getTime() - t.getTime()) / 1000);
  if (secs < 45) return 'just now';
  const mins = Math.round(secs / 60);
  if (mins < 60) return `${mins} min ago`;
  const hours = Math.round(mins / 60);
  if (hours < 24) return `${hours} h ago`;
  const days = Math.round(hours / 24);
  return `${days} d ago`;
}

export function absoluteTime(at: string | undefined): string {
  if (isNever(at)) return 'Never';
  return new Date(at as string).toLocaleString('en-US', {
    timeZone: 'America/Chicago',
    month: 'short',
    day: 'numeric',
    hour: 'numeric',
    minute: '2-digit',
  });
}

// Pill colors for categories and tags. A value always gets the same color,
// wherever it appears.
const PILL_COLORS = ['blue', 'teal', 'purple', 'orange', 'green', 'pink', 'cyan', 'red', 'yellow'] as const;
export type PillColor = (typeof PILL_COLORS)[number];

export function pillColor(value: string): PillColor {
  let h = 0;
  for (const ch of value.toLowerCase()) h = (h * 31 + ch.charCodeAt(0)) >>> 0;
  return PILL_COLORS[h % PILL_COLORS.length];
}

// prettyLabel turns a folder name such as "development-delivery" into
// "Development delivery".
export function prettyLabel(value: string): string {
  const s = value.replace(/[-_]+/g, ' ').trim();
  return s ? s[0].toUpperCase() + s.slice(1) : s;
}

// splitAgent splits "<agent>@<profile>" (an agent's Ilekun profile).
export function splitAgent(id: string): { agent: string; profile: string } {
  const i = id.indexOf('@');
  return i < 0 ? { agent: id, profile: '' } : { agent: id.slice(0, i), profile: id.slice(i + 1) };
}

// orderAgents lists each agent followed by its profiles.
export function orderAgents(ids: string[]): string[] {
  return [...ids].sort((a, b) => {
    const x = splitAgent(a);
    const y = splitAgent(b);
    return x.agent.localeCompare(y.agent) || (x.profile === '' ? -1 : y.profile === '' ? 1 : x.profile.localeCompare(y.profile));
  });
}

export function shortSha(sha: string): string {
  return sha ? sha.slice(0, 8) : '—';
}

export function formatBytes(n: number): string {
  if (n < 1024) return `${n} B`;
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KiB`;
  return `${(n / (1024 * 1024)).toFixed(1)} MiB`;
}

// principalLabel turns an audit principal ("human:<subject>", "agent:<id>")
// into readable text.
// The signed-in person sees “You”; other identities remain distinguishable.
// Other people show by the name the gateway last gave them, when known.
export function principalLabel(p: string, selfSubject?: string, names?: Record<string, string>): string {
  if (selfSubject && p === selfSubject) return 'You';
  if (p.startsWith('agent:')) return `Agent ${p.slice(6)}`;
  if (p.startsWith('human:')) {
    if (selfSubject && p.slice(6) === selfSubject) return 'You';
    return names?.[p] ?? p.slice(6);
  }
  return p;
}
