import { useMemo, useSyncExternalStore } from 'react';

const routes = ['status', 'assignments', 'sources', 'agents', 'instructions', 'activity'] as const;
export type Route = (typeof routes)[number];
export function routeFromHash(hash: string): Route {
  const name = hash.replace(/^#\/?/, '').split('?')[0];
  return routes.find(route => route === name) ?? 'status';
}
function subscribe(change: () => void) {
  window.addEventListener('hashchange', change);
  return () => window.removeEventListener('hashchange', change);
}
export const useHash = () => useSyncExternalStore(subscribe, () => window.location.hash);
export function useHashParams() {
  const hash = useHash();
  return useMemo(() => new URLSearchParams(hash.includes('?') ? hash.slice(hash.indexOf('?') + 1) : ''), [hash]);
}
export const sourceHref = (id: string, review = false) => '#/sources?' + new URLSearchParams(review ? { id, review: '1' } : { id });
export const agentHref = (id: string) => '#/agents?' + new URLSearchParams({ id });
export const instructionsHref = () => '#/instructions';
// clearHashParams keeps the route but drops its parameters once a screen has
// acted on them, so closing what a deep link opened does not reopen it. It
// replaces the history entry: Back still returns to where the link was used.
export function clearHashParams() {
  const hash = window.location.hash;
  const i = hash.indexOf('?');
  if (i < 0) return;
  window.history.replaceState(window.history.state, '', hash.slice(0, i));
  window.dispatchEvent(new HashChangeEvent('hashchange'));
}
