import type { Source } from '../api';
import { shortSha } from '../format';
import { StatusBadge } from './StatusBadge';

/** Non-interactive: callers supply one primary link and keep row actions siblings. */
export function SourceSummary({ source }: { source: Source }) {
  return <span className="source-summary">
    <strong>{source.id}</strong>
    <StatusBadge status={source.status} />
    <span className="source-version">{source.serving_sha ? <>Serving <code>{shortSha(source.serving_sha)}</code></> : 'Nothing served'}</span>
  </span>;
}
