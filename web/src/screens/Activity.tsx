import { useEffect, useState } from 'react';
import { VStack, HStack } from '@astryxdesign/core/Layout';
import { Heading, Text } from '@astryxdesign/core/Text';
import { Button } from '@astryxdesign/core/Button';
import { EmptyState } from '@astryxdesign/core/EmptyState';
import { Spinner } from '@astryxdesign/core/Spinner';
import { api, errorMessage, type Activity as Entry } from '../api';
import { absoluteTime, principalLabel, relativeTime } from '../format';
import { eventSummary } from '../activityFormat';
import { ErrorBanner } from '../components/ErrorBanner';

const LIMIT = 200;

// detailText renders the JSON detail as "key: value" pairs.
export function detailText(detail: string): string {
  try {
    const obj = JSON.parse(detail) as Record<string, unknown>;
    return Object.entries(obj)
      .map(([k, v]) => `${k}: ${Array.isArray(v) ? v.join(', ') : typeof v === 'object' && v !== null ? JSON.stringify(v) : String(v)}`)
      .join(' · ');
  } catch {
    return detail;
  }
}

export function Activity({ selfSubject }: { selfSubject: string }) {
  const [entries, setEntries] = useState<Entry[] | null>(null);
  const [error, setError] = useState<string | null>(null);

  const load = () => {
    setError(null);
    api.activity(LIMIT).then(setEntries).catch((e) => setError(errorMessage(e)));
  };
  useEffect(load, []);

  return (
    <VStack gap={4}>
      <HStack gap={3} wrap="wrap" vAlign="end" justify="between">
        <VStack gap={1}>
          <Heading level={1}>Activity</Heading>
          <Text type="body" color="secondary">Every change made here or through the admin MCP, newest first.</Text>
        </VStack>
        <Button variant="secondary" label="Reload" onClick={load} />
      </HStack>
      <ErrorBanner error={error} />
      {!entries && !error && <Spinner label="Loading activity" />}
      {entries && entries.length === 0 && <EmptyState title="Nothing yet" description="Changes show up here." />}
      {entries && entries.length > 0 && (
        <>
          {/* One stacked row per event at every width: the old four-column
              table made each event a screen tall on a phone. */}
          <ul className="activity-list">
            {entries.map((e) => (
              <li key={e.id}>
                <div className="activity-head">
                  <strong>{eventSummary(e)}</strong>
                  <span className="activity-meta">
                    {principalLabel(e.principal, selfSubject)} · <time dateTime={e.at} title={absoluteTime(e.at)}>{relativeTime(e.at)}</time>
                  </span>
                </div>
                <div className="activity-detail"><code>{e.action}</code> {detailText(e.detail)}</div>
              </li>
            ))}
          </ul>
          {entries.length >= LIMIT && (
            <Text type="supporting" color="secondary">Showing the latest {LIMIT} changes.</Text>
          )}
        </>
      )}
    </VStack>
  );
}
