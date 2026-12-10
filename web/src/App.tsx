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
import { Instructions } from './screens/instructions/Instructions';
import { useInstructionAccess } from './screens/instructions/shared';
import { SkillReader, type ReaderTarget } from './components/SkillReader';
import { ErrorBanner } from './components/ErrorBanner';

import { useHash, routeFromHash, type Route } from './routing';
export { routeFromHash } from './routing';
const ROUTES: { id: Route; label: string; icon: 'info' | 'viewColumns' | 'upload' | 'wrench' | 'clock' | 'copy' }[] = [
  { id: 'status', label: 'Status', icon: 'info' },
  { id: 'assignments', label: 'Assignments', icon: 'viewColumns' },
  { id: 'sources', label: 'Sources', icon: 'upload' },
  { id: 'agents', label: 'Agents', icon: 'wrench' },
  // Instructions is shown only when /api/instructions/config answers 200, i.e.
  // when this person is listed in browser.instruction_admins (D25). A nav item
  // that always answered 403 would be worse than none.
  { id: 'instructions', label: 'Instructions', icon: 'copy' },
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

  // One read of the instruction config for the whole app: it both decides
  // whether the nav item exists and gives the screens their limits, so a
  // person who is not an instruction admin never sees a link that 403s.
  const access = useInstructionAccess();
  const routes = ROUTES.filter((r) => r.id !== 'instructions' || access.allowed);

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
        {routes.map((r) => (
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
          {route === 'instructions' && <Instructions config={access.config} error={access.error} retry={access.retry} />}
          <SkillReader target={reader} onClose={() => setReader(null)} />
        </>
      )}
    </AppShell>
  );
}
