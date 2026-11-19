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

export type Route = 'status' | 'assignments' | 'sources' | 'agents' | 'activity';
const ROUTES: { id: Route; label: string; icon: string }[] = [
  { id: 'status', label: 'Status', icon: 'home' },
  { id: 'assignments', label: 'Assignments', icon: 'grid' },
  { id: 'sources', label: 'Sources', icon: 'folder' },
  { id: 'agents', label: 'Agents', icon: 'user' },
  { id: 'activity', label: 'Activity', icon: 'clock' },
];

export function routeFromHash(hash: string): Route {
  const id = hash.replace(/^#\/?/, '');
  return (ROUTES.find((r) => r.id === id)?.id ?? 'status') as Route;
}

export function App() {
  const [route, setRoute] = useState<Route>(() => routeFromHash(window.location.hash));
  const [session, setSession] = useState<Session | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [reader, setReader] = useState<ReaderTarget | null>(null);

  useEffect(() => {
    const onHash = () => setRoute(routeFromHash(window.location.hash));
    window.addEventListener('hashchange', onHash);
    return () => window.removeEventListener('hashchange', onHash);
  }, []);

  useEffect(() => {
    loadSession()
      .then(setSession)
      .catch((e) => setError(errorMessage(e)));
  }, []);

  const sideNav = (
    <SideNav
      header={
        <VStack gap={0.5}>
          <Text type="large" weight="semibold">Skills</Text>
          <Text type="supporting" color="secondary">skills.example.com</Text>
        </VStack>
      }
      footer={session ? <Text type="supporting" color="secondary">Signed in as {session.name || 'you'}</Text> : undefined}
    >
      <SideNavSection title="Manage" isHeaderHidden>
        {ROUTES.map((r) => (
          <SideNavItem key={r.id} label={r.label} href={`#/${r.id}`} isSelected={route === r.id} />
        ))}
      </SideNavSection>
    </SideNav>
  );

  return (
    <AppShell sideNav={sideNav} contentPadding={6} variant="section">
      {error && <ErrorBanner error={error} />}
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
