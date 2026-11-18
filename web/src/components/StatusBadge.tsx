import { Badge } from '@astryxdesign/core/Badge';
import type { SourceStatus } from '../api';
import { statusInfo } from '../format';

export function StatusBadge({ status }: { status: SourceStatus }) {
  const info = statusInfo[status] ?? { label: status, tone: 'neutral' as const };
  return <Badge variant={info.tone} label={info.label} />;
}
