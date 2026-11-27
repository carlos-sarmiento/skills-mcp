import { useEffect, useState } from 'react';
import { AppShell } from '@astryxdesign/core/AppShell';
import { SideNav, SideNavItem, SideNavSection } from '@astryxdesign/core/SideNav';
import { Text } from '@astryxdesign/core/Text';
import { VStack } from '@astryxdesign/core/Layout';
import { Spinner } from '@astryxdesign/core/Spinner';
import { loadSession, errorMessage, type Session } from './api';
import { Assignments } from './screens/Assignments';
import { Dashboard } from './screens/Dashboard';
import { Sources } from './screens/Sources';
import { Agents } from './screens/Agents';
import { Activity } from './screens/Activity';
import { SkillReader, type ReaderTarget } from './components/SkillReader';
import { ErrorBanner } from './components/ErrorBanner';

import { useHash, routeFromHash, type Route } from './routing';
export { routeFromHash } from './routing';
const ROUTES: { id: Route; label: string; icon: 'info' | 'viewColumns' | 'upload' | 'wrench' | 'clock' }[] = [
  { id: 'status', label: 'Status', icon: 'info' },
  { id: 'assignments', label: 'Assignments', icon: 'viewColumns' },
  { id: 'sources', label: 'Sources', icon: 'upload' },
  { id: 'agents', label: 'Agents', icon: 'wrench' },
  { id: 'activity', label: 'Activity', icon: 'clock' },
];


export function App() {
  const route = routeFromHash(useHash());
  const [session, setSession] = useState<Session | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [reader, setReader] = useState<ReaderTarget | null>(null);



  const [attempt, setAttempt] = useState(0);
  useEffect(() => {
    setError(null);
    loadSession()
      .then(setSession)
      .catch((e) => setError(errorMessage(e)));
  }, [attempt]);

  const sideNav = (
    <SideNav
      header={
        <VStack gap={0.5}>
          <Text type="large" weight="semibold">Skills</Text>
          <Text type="supporting" color="secondary">Skill delivery console</Text>
        </VStack>
      }
      footer={session ? <Text type="supporting" color="secondary">Signed in as {session.name || session.subject}</Text> : undefined}
    >
      <SideNavSection title="Manage" isHeaderHidden>
        {ROUTES.map((r) => (
          <SideNavItem key={r.id} label={r.label} icon={r.icon} href={`#/${r.id}`} isSelected={route === r.id} />
        ))}
      </SideNavSection>
    </SideNav>
  );

  return (
    <AppShell sideNav={sideNav} contentPadding={6} variant="section">
      {error && <ErrorBanner title="Couldn’t load your session" error={error} onRetry={() => setAttempt(a => a + 1)} />}
      {!session && !error && <Spinner label="Signing in" />}
      {session && (
        <>
          {route === 'status' && <Dashboard selfSubject={session.subject} />}
          {route === 'assignments' && <Assignments onOpenSkill={setReader} />}
          {route === 'sources' && <Sources onOpenSkill={setReader} />}
          {route === 'agents' && <Agents />}
          {route === 'activity' && <Activity selfSubject={session.subject} />}
          <SkillReader target={reader} onClose={() => setReader(null)} />
        </>
      )}
    </AppShell>
  );
}
