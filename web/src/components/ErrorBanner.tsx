import { Banner } from '@astryxdesign/core/Banner';

export function ErrorBanner({ error, onDismiss }: { error: string | null; onDismiss?: () => void }) {
  if (!error) return null;
  return (
    <Banner
      status="error"
      title="That didn’t work"
      description={error}
      isDismissable={onDismiss !== undefined}
      onDismiss={onDismiss}
    />
  );
}
