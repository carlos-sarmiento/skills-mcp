/// <reference types="vite/client" />
import { describe, expect, it } from 'vitest';
import { ACTIONS } from './activitySearch';

// The Go service source, read at test time, so the Action filter cannot miss
// an action the server writes to the audit log.
const goFiles = import.meta.glob(['../../internal/**/*.go', '!../../internal/**/*_test.go'], {
  query: '?raw',
  import: 'default',
  eager: true,
}) as Record<string, string>;

describe('Action filter', () => {
  it('offers every action the server writes to the audit log', () => {
    const server = new Set<string>();
    for (const src of Object.values(goFiles)) {
      for (const m of src.matchAll(/\.Audit\(ctx,\s*[^,]+,\s*"([^"]+)"/g)) server.add(m[1]);
    }
    expect(server.size).toBeGreaterThan(10);
    expect(ACTIONS.map((a) => String(a.value)).sort()).toEqual([...server].sort());
  });
});
