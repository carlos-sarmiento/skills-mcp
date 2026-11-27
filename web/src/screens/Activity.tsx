import { useCallback, useEffect, useRef, useState } from 'react';
import { VStack, HStack } from '@astryxdesign/core/Layout';
import { Heading, Text } from '@astryxdesign/core/Text';
import { Button } from '@astryxdesign/core/Button';
import { PowerSearch, type PowerSearchFilter } from '@astryxdesign/core/PowerSearch';
import { EmptyState } from '@astryxdesign/core/EmptyState';
import { Spinner } from '@astryxdesign/core/Spinner';
import { api, errorMessage, type Activity as Entry, type Names } from '../api';
import { absoluteTime, principalLabel, relativeTime } from '../format';
import { eventSummary } from '../activityFormat';
import { ErrorBanner } from '../components/ErrorBanner';
import { activityQuery, activitySearch, type ActivityQuery } from '../activitySearch';

export const PAGE = 100;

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
  const [nextBefore, setNextBefore] = useState<number | undefined>(undefined);
  const [names, setNames] = useState<Names>({});
  const [error, setError] = useState<string | null>(null);
  const [filters, setFilters] = useState<readonly PowerSearchFilter[]>([]);
  const { query, ignored } = activityQuery(filters);
  const queryKey = JSON.stringify(query);
  const searching = Object.keys(query).length > 0;
  const [loadingOlder, setLoadingOlder] = useState(false);
  // Only the newest search may land: typing fast must not show an older
  // query's results, and "Show older" must not append to a different search.
  const seq = useRef(0);

  const load = useCallback((q: ActivityQuery) => {
    const mine = ++seq.current;
    setError(null);
    api
      .activityPage({ limit: PAGE, ...q })
      .then((p) => {
        if (mine !== seq.current) return;
        setEntries(p.activity);
        setNextBefore(p.nextBefore);
        setNames(p.names);
      })
      .catch((e) => {
        if (mine === seq.current) setError(errorMessage(e));
      });
  }, []);

  useEffect(() => {
    load(JSON.parse(queryKey) as ActivityQuery);
  }, [queryKey, load]);

  const older = async () => {
    if (!nextBefore) return;
    const mine = seq.current;
    setLoadingOlder(true);
    try {
      const p = await api.activityPage({ limit: PAGE, before: nextBefore, ...query });
      if (mine !== seq.current) return;
      setEntries((cur) => [...(cur ?? []), ...p.activity]);
      setNextBefore(p.nextBefore);
      setNames((cur) => ({ ...cur, ...p.names }));
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setLoadingOlder(false);
    }
  };

  return (
    <VStack gap={4}>
      <HStack gap={3} wrap="wrap" vAlign="end" justify="between">
        <VStack gap={1}>
          <Heading level={1}>Activity</Heading>
          <Text type="body" color="secondary">Every change made here or through the admin MCP, newest first.</Text>
        </VStack>
        <Button variant="secondary" label="Reload" onClick={() => load(query)} />
      </HStack>
      <PowerSearch
        config={activitySearch}
        filters={filters}
        onChange={setFilters}
        label="Search and filter activity"
        placeholder="Search changes, or filter by action or who made them"
        startIcon="search"
        hasClear
        status={ignored > 0 ? { type: 'warning', message: `Only the newest filter for each field is used; ${ignored} older one${ignored === 1 ? ' is' : 's are'} ignored.` } : undefined}
      />
      <ErrorBanner error={error} onDismiss={() => setError(null)} />
      {!entries && !error && <Spinner label="Loading activity" />}
      {entries && entries.length === 0 && (
        <EmptyState title={searching ? 'No matches' : 'Nothing yet'} description={searching ? 'No change matches these filters.' : 'Changes show up here.'} />
      )}
      {entries && entries.length > 0 && (
        <>
          {/* One stacked row per event at every width: a four-column table
              made each event a screen tall on a phone. */}
          <ul className="activity-list" aria-label="Changes">
            {entries.map((e) => (
              <li key={e.id}>
                <div className="activity-head">
                  <strong>{eventSummary(e)}</strong>
                  <span className="activity-meta">
                    {principalLabel(e.principal, selfSubject, names)} · <time dateTime={e.at} title={absoluteTime(e.at)}>{relativeTime(e.at)}</time>
                  </span>
                </div>
                <div className="activity-detail"><code>{e.action}</code> {detailText(e.detail)}</div>
              </li>
            ))}
          </ul>
          <HStack gap={3} vAlign="center" wrap="wrap">
            <Text type="supporting" color="secondary">
              {nextBefore ? `Showing the latest ${entries.length} changes.` : `${entries.length} change${entries.length === 1 ? '' : 's'}${searching ? ' match' : ''}, all shown.`}
            </Text>
            {nextBefore && <Button variant="secondary" label="Show older" isLoading={loadingOlder} onClick={() => void older()} />}
          </HStack>
        </>
      )}
    </VStack>
  );
}
