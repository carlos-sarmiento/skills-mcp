import { useSyncExternalStore } from 'react';

// Phone layout breakpoint, kept in step with the @media(max-width:700px)
// rule in styles.css.
export const NARROW_QUERY = '(max-width: 700px)';

function subscribe(cb: () => void) {
  const mq = window.matchMedia(NARROW_QUERY);
  mq.addEventListener?.('change', cb);
  return () => mq.removeEventListener?.('change', cb);
}

// useNarrow reports whether the screen is phone width, for screens whose wide
// tables become stacked cards there.
export function useNarrow(): boolean {
  return useSyncExternalStore(subscribe, () => window.matchMedia(NARROW_QUERY).matches, () => false);
}
