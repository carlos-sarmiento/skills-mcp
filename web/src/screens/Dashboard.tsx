import { useEffect, useState } from 'react';
import { VStack, HStack } from '@astryxdesign/core/Layout';
import { Heading, Text } from '@astryxdesign/core/Text';
import { Card } from '@astryxdesign/core/Card';
import { Badge } from '@astryxdesign/core/Badge';
import { Button } from '@astryxdesign/core/Button';
import { Link } from '@astryxdesign/core/Link';
import { Spinner } from '@astryxdesign/core/Spinner';
import { api, errorMessage, type Agent, type Source } from '../api';
import { absoluteTime, isNever, principalLabel, relativeTime, splitAgent, statusInfo } from '../format';
import { SourceSummary } from '../components/SourceSummary';
import { sourceHref, agentHref } from '../routing';
import { ErrorBanner } from '../components/ErrorBanner';
import { eventSummary } from '../activityFormat';

export type Issue = { id: string; tone: 'error' | 'warning'; title: string; detail: string; href: string };

const DAY = 24 * 60 * 60 * 1000;

// attention lists what needs a look, worst first: sources that serve
// nothing or can't be checked, and agents short of their skills.
export function attention(sources: Source[], agents: Agent[], now: Date = new Date()): Issue[] {
  const out: Issue[] = [];
  for (const s of sources) {
    if (s.status === 'flagged') {
      out.push({ id: 'src-flag-' + s.id, tone: 'error', title: s.id + ' is flagged', detail: 'The safety scan flagged its latest commit. Nothing from it is served until you review and approve it.', href: sourceHref(s.id, true) });
    } else if (s.status === 'scan_failed') {
      out.push({ id: 'src-scanfail-' + s.id, tone: 'error', title: s.id + ': scan failed', detail: s.scan_error || 'The safety scan failed. Nothing is served until it passes.', href: sourceHref(s.id) });
    } else if (s.status === 'scan_pending' || s.status === 'never_synced') {
      out.push({ id: 'src-wait-' + s.id, tone: 'warning', title: s.id + ': ' + statusInfo[s.status].label.toLowerCase(), detail: statusInfo[s.status].help, href: sourceHref(s.id) });
    }
    const invalid = s.invalid_skills?.length ?? 0;
    if (invalid) out.push({ id: 'src-invalid-' + s.id, tone: 'warning', title: s.id + ': ' + invalid + ' invalid skill' + (invalid === 1 ? '' : 's'), detail: 'See the validation reasons. These skills cannot be assigned or served.', href: sourceHref(s.id) });
    if (s.last_error) {
      out.push({ id: 'src-err-' + s.id, tone: 'warning', title: s.id + ': last check failed', detail: s.last_error, href: sourceHref(s.id) });
    } else if (s.poll_every_seconds > 0 && !isNever(s.last_poll_at)) {
      const late = now.getTime() - new Date(s.last_poll_at).getTime() > 3 * s.poll_every_seconds * 1000;
      if (late) out.push({ id: 'src-late-' + s.id, tone: 'warning', title: s.id + ' has not been checked lately', detail: 'Last checked ' + relativeTime(s.last_poll_at, now) + '.', href: sourceHref(s.id) });
    }
  }
  // An agent is connected when it or any of its profiles is: a profile
  // that sits unused for days is normal and is never an alert on its own.
  const lastSeen = new Map<string, number>();
  for (const a of agents) {
    if (isNever(a.last_seen_at)) continue;
    const base = splitAgent(a.id).agent;
    const t = new Date(a.last_seen_at).getTime();
    if (t > (lastSeen.get(base) ?? -Infinity)) lastSeen.set(base, t);
  }
  for (const a of agents) {
    if (a.served.length < a.assigned.length) {
      out.push({ id: 'agent-short-' + a.id, tone: 'warning', title: a.id + ' gets ' + a.served.length + ' of ' + a.assigned.length + ' skills', detail: 'See which assigned skills are unavailable and inspect their sources.', href: agentHref(a.id) });
    }
    const seen = lastSeen.get(a.id);
    const quiet = !splitAgent(a.id).profile && a.assigned.length > 0 && (seen === undefined || now.getTime() - seen > 3 * DAY);
    if (quiet) {
      out.push({ id: 'agent-quiet-' + a.id, tone: 'warning', title: a.id + ' has not connected ' + (seen === undefined ? 'yet' : 'for ' + relativeTime(new Date(seen).toISOString(), now).replace(' ago', '')), detail: 'It has skills assigned but has not fetched them recently.', href: agentHref(a.id) });
    }
  }
  return out.sort((x, y) => (x.tone === y.tone ? 0 : x.tone === 'error' ? -1 : 1));
}

function Stat({ label, value, note, tone }: { label: string; value: number; note: string; tone?: 'success' | 'warning' | 'error' }) {
  return (
    <Card padding={4}>
      <VStack gap={1}>
        <Text type="supporting" color="secondary">{label}</Text>
        <span className={'stat-value' + (tone ? ' stat-' + tone : '')}>{value.toLocaleString('en-US')}</span>
        <Text type="supporting" color="secondary">{note}</Text>
      </VStack>
    </Card>
  );
}

// Keep last-good data on refresh failure. Ignore responses after a retry or unmount.
function useRead<T>(read: () => Promise<T>) {
  const [attempt, setAttempt] = useState(0);
  const [state, setState] = useState<{ data?: T; error: string | null; loading: boolean }>({ loading: true, error: null });
  useEffect(() => {
    let current = true;
    setState(s => ({ ...s, loading: true, error: null }));
    read().then(data => { if (current) setState({ data, error: null, loading: false }); },
      e => { if (current) setState(s => ({ ...s, loading: false, error: errorMessage(e) })); });
    return () => { current = false; };
  }, [attempt, read]);
  return { ...state, retry: () => setAttempt(n => n + 1) };
}
const readHealth = () => Promise.all([api.sources(), api.agents()]);
const readChanges = () => api.activity(8);

export function Dashboard({ selfSubject }: { selfSubject: string }) {
  const health = useRead(readHealth);
  const changes = useRead(readChanges);
  const [sources, agents] = health.data ?? [[], []];
  const activity = changes.data?.activity;
  const names = changes.data?.names;
  const issues = attention(sources, agents);
  const serving = sources.filter((s) => s.status === 'serving').length;
  const skills = sources.reduce((n, s) => n + (s.serving_sha ? s.skills.length : 0), 0);
  const blocked = sources.reduce((n, s) => n + (s.serving_sha ? 0 : s.skills.length), 0);
  const invalid = sources.reduce((n, s) => n + (s.invalid_skills?.length ?? 0), 0);
  const bases = agents.filter((a) => !splitAgent(a.id).profile);
  const profiles = agents.length - bases.length;
  const delivered = agents.reduce((n, a) => n + a.served.length, 0);

  return (
    <VStack gap={5}>
      <HStack gap={3} wrap="wrap" vAlign="end" justify="between">
        <VStack gap={1}>
          <Heading level={1}>Status</Heading>
          <Text type="body" color="secondary">What skills-mcp is serving right now, and anything that needs a look.</Text>
        </VStack>
        <Button variant="secondary" label="Reload" onClick={() => { health.retry(); changes.retry(); }} isLoading={health.loading || changes.loading} />
      </HStack>
      <ErrorBanner title="Couldn’t load source and agent health" error={health.error} onRetry={health.retry} />
      {health.loading && !health.data && <Spinner label="Loading status" />}
      {health.data && <>

      {issues.length > 0 && <button type="button" className="attention-jump" onClick={() => document.getElementById('attention')?.focus()}>{issues.length} {issues.length === 1 ? 'issue needs' : 'issues need'} attention ↓</button>}
      <div className="status-metrics">
        <Stat label="Sources serving" value={serving} note={'of ' + sources.length + ' sources'} tone={serving === sources.length ? 'success' : 'warning'} />
        <Stat label="Skills available" value={skills} note={blocked + ' valid held back · ' + invalid + ' invalid'} tone={blocked || invalid ? 'warning' : undefined} />
        <Stat label="Agents" value={bases.length} note={profiles ? profiles + ' profile' + (profiles > 1 ? 's' : '') : 'no profiles'} />
        <Stat label="Servable assignments" value={delivered} note="across all agents and profiles" />
      </div>

      <Card padding={4} maxWidth={1100}>
        <VStack gap={3}>
          <h2 className="attention-title" id="attention" tabIndex={-1}>Needs a look</h2>
          {issues.length === 0 ? (
            <HStack gap={2} vAlign="center">
              <Badge variant="success" label="All clear" />
              <Text type="body">Every source is serving and every agent gets all its skills.</Text>
            </HStack>
          ) : (
            <ul className="issue-list">
              {issues.map((i) => (
                <li key={i.id}><a className="issue-target" href={i.href}>
                  <Badge variant={i.tone} label={i.tone === 'error' ? 'Blocked' : 'Check'} />
                  <VStack gap={0.5}>
                    <strong>{i.title}</strong>
                    <Text type="supporting" color="secondary">{i.detail}</Text>
                  </VStack>
                </a></li>
              ))}
            </ul>
          )}
        </VStack>
      </Card>

      </>}
      <div className="status-panels">
        {health.data &&
        <Card padding={4}>
          <VStack gap={3}>
            <HStack justify="between" vAlign="center">
              <Heading level={2}>Sources</Heading>
              <Link href="#/sources" label="All sources">All sources</Link>
            </HStack>
            <ul className="row-list dashboard-sources">
              {sources.map(s => <li key={s.id}><a href={sourceHref(s.id)}><SourceSummary source={s} /><small className="dashboard-source-meta">{s.skills.length} valid skills · checked {relativeTime(s.last_poll_at)}</small></a></li>)}
            </ul>
          </VStack>
        </Card>}
        <Card padding={4}>
          <VStack gap={3}>
            <HStack justify="between" vAlign="center">
              <Heading level={2}>Recent changes</Heading>
              <Link href="#/activity" label="All activity">All activity</Link>
            </HStack>
            <ErrorBanner title="Couldn’t load recent changes" error={changes.error} onRetry={changes.retry} />
            {changes.loading && !activity && <Spinner label="Loading recent changes" />}
            {activity && (activity.length === 0 ? (
              <Text type="body" color="secondary">Nothing yet.</Text>
            ) : (
              <ul className="row-list">
                {activity.map((a) => (
                  <li key={a.id}>
                    <Text type="body" weight="semibold">{eventSummary(a)}</Text>
                    <span title={absoluteTime(a.at)}><Text type="supporting" color="secondary">{relativeTime(a.at)}</Text></span>
                    <Text type="supporting" color="secondary">
                      {principalLabel(a.principal, selfSubject, names)}
                    </Text>
                  </li>
                ))}
              </ul>
            ))}
          </VStack>
        </Card>
      </div>
    </VStack>
  );
}
