import { useCallback, useEffect, useState } from 'react';
import { VStack, HStack } from '@astryxdesign/core/Layout';
import { Heading, Text } from '@astryxdesign/core/Text';
import { Card } from '@astryxdesign/core/Card';
import { Grid } from '@astryxdesign/core/Grid';
import { Badge } from '@astryxdesign/core/Badge';
import { Button } from '@astryxdesign/core/Button';
import { Link } from '@astryxdesign/core/Link';
import { Spinner } from '@astryxdesign/core/Spinner';
import { api, errorMessage, type Activity, type Agent, type Source } from '../api';
import { absoluteTime, isNever, principalLabel, relativeTime, splitAgent, statusInfo } from '../format';
import { StatusBadge } from '../components/StatusBadge';
import { ErrorBanner } from '../components/ErrorBanner';
import { detailText } from './Activity';

export type Issue = { id: string; tone: 'error' | 'warning'; title: string; detail: string; href: string };

const DAY = 24 * 60 * 60 * 1000;

// attention lists what needs a look, worst first: sources that serve
// nothing or can't be checked, and agents short of their skills.
export function attention(sources: Source[], agents: Agent[], now: Date = new Date()): Issue[] {
  const out: Issue[] = [];
  for (const s of sources) {
    if (s.status === 'flagged') {
      out.push({ id: 'src-flag-' + s.id, tone: 'error', title: s.id + ' is flagged', detail: 'The safety scan flagged its latest commit. Nothing from it is served until you review and approve it.', href: '#/sources' });
    } else if (s.status === 'scan_failed') {
      out.push({ id: 'src-scanfail-' + s.id, tone: 'error', title: s.id + ': scan failed', detail: s.scan_error || 'The safety scan failed. Nothing is served until it passes.', href: '#/sources' });
    } else if (s.status === 'scan_pending' || s.status === 'never_synced') {
      out.push({ id: 'src-wait-' + s.id, tone: 'warning', title: s.id + ': ' + statusInfo[s.status].label.toLowerCase(), detail: statusInfo[s.status].help, href: '#/sources' });
    }
    if (s.last_error) {
      out.push({ id: 'src-err-' + s.id, tone: 'warning', title: s.id + ': last check failed', detail: s.last_error, href: '#/sources' });
    } else if (s.poll_every_seconds > 0 && !isNever(s.last_poll_at)) {
      const late = now.getTime() - new Date(s.last_poll_at).getTime() > 3 * s.poll_every_seconds * 1000;
      if (late) out.push({ id: 'src-late-' + s.id, tone: 'warning', title: s.id + ' has not been checked lately', detail: 'Last checked ' + relativeTime(s.last_poll_at, now) + '.', href: '#/sources' });
    }
  }
  for (const a of agents) {
    if (a.served.length < a.assigned.length) {
      out.push({ id: 'agent-short-' + a.id, tone: 'warning', title: a.id + ' gets ' + a.served.length + ' of ' + a.assigned.length + ' skills', detail: 'Some assigned skills come from a source that serves nothing right now.', href: '#/agents' });
    }
    const quiet = !splitAgent(a.id).profile && a.assigned.length > 0 && (isNever(a.last_seen_at) || now.getTime() - new Date(a.last_seen_at).getTime() > 3 * DAY);
    if (quiet) {
      out.push({ id: 'agent-quiet-' + a.id, tone: 'warning', title: a.id + ' has not connected ' + (isNever(a.last_seen_at) ? 'yet' : 'for ' + relativeTime(a.last_seen_at, now).replace(' ago', '')), detail: 'It has skills assigned but has not fetched them recently.', href: '#/agents' });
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

export function Dashboard({ selfSubject }: { selfSubject: string }) {
  const [data, setData] = useState<{ sources: Source[]; agents: Agent[]; activity: Activity[] } | null>(null);
  const [error, setError] = useState<string | null>(null);

  const load = useCallback(() => {
    Promise.all([api.sources(), api.agents(), api.activity(8)])
      .then(([sources, agents, activity]) => setData({ sources, agents, activity }))
      .catch((e) => setError(errorMessage(e)));
  }, []);
  useEffect(load, [load]);

  if (!data) {
    return (
      <VStack gap={4}>
        <Heading level={1}>Status</Heading>
        <ErrorBanner error={error} onDismiss={() => setError(null)} />
        {!error && <Spinner label="Loading status" />}
      </VStack>
    );
  }
  const { sources, agents, activity } = data;
  const issues = attention(sources, agents);
  const serving = sources.filter((s) => s.status === 'serving').length;
  const skills = sources.reduce((n, s) => n + (s.serving_sha ? s.skills.length : 0), 0);
  const blocked = sources.reduce((n, s) => n + (s.serving_sha ? 0 : s.skills.length), 0);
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
        <Button variant="secondary" label="Reload" onClick={load} />
      </HStack>
      <ErrorBanner error={error} onDismiss={() => setError(null)} />

      <Grid columns={{ minWidth: 200, repeat: 'fill' }} gap={3}>
        <Stat label="Sources serving" value={serving} note={'of ' + sources.length + ' sources'} tone={serving === sources.length ? 'success' : 'warning'} />
        <Stat label="Skills available" value={skills} note={blocked ? blocked + ' more held back' : 'none held back'} tone={blocked ? 'warning' : undefined} />
        <Stat label="Agents" value={bases.length} note={profiles ? profiles + ' profile' + (profiles > 1 ? 's' : '') : 'no profiles'} />
        <Stat label="Skills delivered" value={delivered} note="across all agents and profiles" />
        <Stat label="Need a look" value={issues.length} note={issues.length ? 'see below' : 'all clear'} tone={issues.length ? (issues.some((i) => i.tone === 'error') ? 'error' : 'warning') : 'success'} />
      </Grid>

      <Card padding={4} maxWidth={1100}>
        <VStack gap={3}>
          <Heading level={2}>Needs a look</Heading>
          {issues.length === 0 ? (
            <HStack gap={2} vAlign="center">
              <Badge variant="success" label="All clear" />
              <Text type="body">Every source is serving and every agent gets all its skills.</Text>
            </HStack>
          ) : (
            <ul className="issue-list">
              {issues.map((i) => (
                <li key={i.id}>
                  <Badge variant={i.tone} label={i.tone === 'error' ? 'Blocked' : 'Check'} />
                  <VStack gap={0.5}>
                    <Link href={i.href} weight="semibold" label={i.title}>{i.title}</Link>
                    <Text type="supporting" color="secondary">{i.detail}</Text>
                  </VStack>
                </li>
              ))}
            </ul>
          )}
        </VStack>
      </Card>

      <Grid columns={{ minWidth: 420, repeat: 'fill' }} gap={4}>
        <Card padding={4}>
          <VStack gap={3}>
            <HStack justify="between" vAlign="center">
              <Heading level={2}>Sources</Heading>
              <Link href="#/sources" label="All sources">All sources</Link>
            </HStack>
            <ul className="row-list">
              {sources.map((s) => (
                <li key={s.id}>
                  <Text type="body" weight="semibold">{s.id}</Text>
                  <StatusBadge status={s.status} />
                  <Text type="supporting" color="secondary">
                    {s.skills.length} skills · {s.serving_sha ? 'version from ' + relativeTime(s.commit_at) : 'nothing served'} · checked {relativeTime(s.last_poll_at)}
                  </Text>
                </li>
              ))}
            </ul>
          </VStack>
        </Card>
        <Card padding={4}>
          <VStack gap={3}>
            <HStack justify="between" vAlign="center">
              <Heading level={2}>Recent changes</Heading>
              <Link href="#/activity" label="All activity">All activity</Link>
            </HStack>
            {activity.length === 0 ? (
              <Text type="body" color="secondary">Nothing yet.</Text>
            ) : (
              <ul className="row-list">
                {activity.map((a) => (
                  <li key={a.id}>
                    <Text type="body" weight="semibold">{a.action.replace(/_/g, ' ')}</Text>
                    <span title={absoluteTime(a.at)}><Text type="supporting" color="secondary">{relativeTime(a.at)}</Text></span>
                    <Text type="supporting" color="secondary" maxLines={1}>
                      {principalLabel(a.principal, selfSubject)} · {detailText(a.detail)}
                    </Text>
                  </li>
                ))}
              </ul>
            )}
          </VStack>
        </Card>
      </Grid>
    </VStack>
  );
}
