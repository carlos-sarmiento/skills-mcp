import { Banner } from '@astryxdesign/core/Banner';
import { Button } from '@astryxdesign/core/Button';

export function ErrorBanner({ error, title = 'That didn’t work', onDismiss, onRetry }: {
  error: string | null; title?: string; onDismiss?: () => void; onRetry?: () => void;
}) {
  if (!error) return null;
  return <Banner role="alert" status="error" title={title} description={error}
    isDismissable={Boolean(onDismiss)} onDismiss={onDismiss}
    endContent={onRetry && <Button label="Retry" variant="secondary" onClick={onRetry} />} />;
}
