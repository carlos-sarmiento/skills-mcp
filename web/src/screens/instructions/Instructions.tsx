// The Instructions route: one nav item, three tabs. The Review tab
// carries the queue count, because that is the number that decides whether
// someone needs to look today.
import { useCallback, useEffect, useState } from 'react';
import { VStack } from '@astryxdesign/core/Layout';
import { instructionsApi } from '../../instructionsApi';
import { TabList, Tab } from '@astryxdesign/core/TabList';
import { Banner } from '@astryxdesign/core/Banner';
import { EmptyState } from '@astryxdesign/core/EmptyState';
import { ErrorBanner } from '../../components/ErrorBanner';
import type { InstructionConfig } from '../../instructionsApi';
import { AgentsEditor } from './AgentsEditor';
import { Segments } from './Segments';
import { Review } from './Review';

type Section = 'agents' | 'segments' | 'review';

// access is the App's single read of /api/instructions/config: the same answer
// that decides whether the nav item exists decides what this screen shows, so
// the two can never disagree.
export function Instructions({ config, error, retry }: {
  config: InstructionConfig | null;
  error: string | null;
  retry: () => void;
}) {
  const [tab, setTab] = useState<Section>('agents');
  const [pending, setPending] = useState(0);
  const [countAttempt, setCountAttempt] = useState(0);

  // The count is read here rather than inside the Review panel: the badge has
  // to say how much is waiting before anyone opens it, which is the whole
  // point of a badge.
  const refreshCount = useCallback(() => setCountAttempt((n) => n + 1), []);
  useEffect(() => {
    if (!config) return;
    let current = true;
    // One row is enough: the response carries the queue's total.
    instructionsApi.reviewQueue(1).then((p) => { if (current) setPending(p.count); }, () => undefined);
    return () => { current = false; };
  }, [config, countAttempt]);

  const openReview = useCallback(() => { setTab('review'); }, []);

  if (error) return <ErrorBanner title="Couldn’t load the instruction settings" error={error} onRetry={retry} />;
  // A 403 from the config route means this person is not listed in
  // browser.instruction_admins, and the nav item is hidden in that case. This
  // state only shows when someone arrives from a stale bookmark.
  if (!config) {
    return (
      <EmptyState title="Instructions are not open to you"
        description="Only the identities in browser.instruction_admins can edit composed agent files. Ask an administrator to be added there." />
    );
  }
  return (
    <VStack gap={4}>
      <TabList value={tab} onChange={(v) => setTab(v as Section)} hasDivider role="tablist">
        <Tab value="agents" label="Agents" panelId="instructions-panel" />
        <Tab value="segments" label="Segments" panelId="instructions-panel" />
        <Tab value="review" label="Review" panelId="instructions-panel"
          endContent={pending > 0 ? <span className="tab-count">{pending}</span> : undefined} />
      </TabList>
      <div id="instructions-panel" role="tabpanel" tabIndex={-1}>
      {tab === 'agents' && <AgentsEditor config={config} />}
      {tab === 'segments' && <Segments config={config} />}
      {tab === 'review' && <Review onChanged={refreshCount} />}
      </div>
      {tab === 'agents' && pending > 0 && (
        <Banner status="warning" title={pending + ' agent change' + (pending === 1 ? '' : 's') + ' waiting to be reviewed'}
          description="An agent edited one of these files since you last looked."
          endContent={<button type="button" className="link-button" onClick={openReview}>Open Review</button>} />
      )}
    </VStack>
  );
}
