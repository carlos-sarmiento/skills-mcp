// Shared pieces for the composed-instruction screens.
import { useCallback, useEffect, useRef, useState } from 'react';
import { VStack } from '@astryxdesign/core/Layout';
import { Badge } from '@astryxdesign/core/Badge';
import { Text } from '@astryxdesign/core/Text';
import { ProgressBar } from '@astryxdesign/core/ProgressBar';
import { instructionsApi, type Diff, type Doc, type InstructionConfig } from '../../instructionsApi';
import { errorMessage } from '../../api';

// useConfig loads the one route that carries every D15 limit. A 403 here means
// this deployment did not list the signed-in person in
// browser.instruction_admins, which is what hides the nav item (D25).
export function useInstructionAccess(): {
  config: InstructionConfig | null;
  allowed: boolean;
  error: string | null;
  retry: () => void;
} {
  const [state, setState] = useState<{ config: InstructionConfig | null; allowed: boolean; error: string | null }>({
    config: null, allowed: false, error: null,
  });
  const [attempt, setAttempt] = useState(0);
  useEffect(() => {
    let current = true;
    instructionsApi
      .config()
      .then((config) => { if (current) setState({ config, allowed: true, error: null }); })
      .catch((e) => {
        if (!current) return;
        // Forbidden is an answer, not a failure: this person is simply not an
        // instruction admin, so the screens are not for them.
        const forbidden = errorMessage(e) && /instruction/i.test(errorMessage(e));
        setState({ config: null, allowed: false, error: forbidden ? null : errorMessage(e) });
      });
    return () => { current = false; };
  }, [attempt]);
  return { ...state, retry: () => setAttempt((n) => n + 1) };
}

// useDebounced runs work after the person stops typing. The preview costs a
// render on the server, so it waits 400 ms rather than firing on
// every keystroke.
export function useDebounced<A extends unknown[]>(run: (...args: A) => void, delay = 400) {
  const timer = useRef<ReturnType<typeof setTimeout> | null>(null);
  const latest = useRef(run);
  latest.current = run;
  useEffect(() => () => { if (timer.current) clearTimeout(timer.current); }, []);
  return useCallback((...args: A) => {
    if (timer.current) clearTimeout(timer.current);
    timer.current = setTimeout(() => latest.current(...args), delay);
  }, [delay]);
}

// sizeTone picks the colour for a size against its limits, using the warning
// threshold rather than a fixed fraction so the bar means what the server means.
export function sizeTone(size: number, warn: number, max: number): 'success' | 'warning' | 'error' {
  if (size > max) return 'error';
  if (size > warn) return 'warning';
  return 'success';
}

// SizeBar shows how full a document is. The numbers are the server's, in the
// doc's own unit, which is bytes for AGENTS.md and UTF-16 code units for the
// three persona files (D15) — so the label says which rather than implying
// bytes. ProgressBar clamps what it displays to its maximum, so the exact size
// and the warning point are stated in their own line: an over-limit file has to
// read "1,200 of 1,000", not "1,000 of 1,000".
export function SizeBar({ size, limit, warn, unit }: { size: number; limit: number; warn: number; unit: string }) {
  const tone = sizeTone(size, warn, limit);
  const u = unitLabel(unit);
  return (
    <VStack gap={1}>
      <ProgressBar
        value={size}
        max={limit}
        label="Document size"
        variant={tone}
        formatValueLabel={() => size.toLocaleString('en-US') + ' / ' + limit.toLocaleString('en-US') + ' ' + u}
      />
      <Text type="supporting" color="secondary" className="size-facts">
        {size.toLocaleString('en-US')} of {limit.toLocaleString('en-US')} {u}
        {' · '}warns above {warn.toLocaleString('en-US')}
      </Text>
      {tone !== 'success' && (
        // Text has no error/warning colour of its own, so the size note takes
        // its colour from a class, the way the Status page's tiles do.
        <Text type="supporting" className={'size-note size-' + tone}>
          {tone === 'error'
            ? 'Over the limit: the server will reject this save.'
            : 'Over the warning size of ' + warn.toLocaleString('en-US') + '. Still saved, but this file is getting long.'}
        </Text>
      )}
    </VStack>
  );
}

export function unitLabel(unit: string): string {
  return unit === 'utf16_code_units' ? 'units' : 'bytes';
}

// DiffView renders a unified diff from the server. The server compares stored
// renders, never a re-render (D10), and leaves the D9 header line out, so what
// is here is the text an agent would see change.
export function DiffView({ diff, empty = 'No change in the text.' }: { diff: Diff | null; empty?: string }) {
  if (!diff) return <Text color="secondary">Loading the diff…</Text>;
  if (diff.equal || diff.lines.length === 0) return <Text color="secondary">{empty}</Text>;
  return (
    <div className="diff" role="group" aria-label="Change from the previous version">
      <div className="diff-counts">
        <Badge variant="success" label={'+' + diff.additions} />
        <Badge variant="error" label={'-' + diff.deletions} />
      </div>
      <ul className="diff-lines">
        {diff.lines.map((l, i) => (
          <li key={i} className={'diff-' + (l.kind === '+' ? 'add' : l.kind === '-' ? 'del' : 'ctx')}>
            <span className="diff-no">{l.line}</span>
            <span className="diff-mark">{l.kind}</span>
            <span className="diff-text">{l.text}</span>
          </li>
        ))}
      </ul>
    </div>
  );
}

// DocTabs is the four-document switch shared by the editor and the segment
// screens, in the order the server's config gives (D15 keeps the persona docs
// separate from AGENTS.md because they are counted in another unit).
export function docLabel(doc: Doc): string {
  return doc === 'agents' ? 'AGENTS.md' : doc.toUpperCase() + '.md';
}

// AuthorBadge says who wrote a revision. An agent's own edit is the one that
// needs reviewing, so it gets a colour of its own.
export function AuthorBadge({ kind }: { kind: string }) {
  const map: Record<string, { label: string; tone: 'info' | 'neutral' | 'warning' | 'success' | 'error' }> = {
    human: { label: 'You', tone: 'info' },
    agent: { label: 'Agent', tone: 'warning' },
    import: { label: 'Imported', tone: 'neutral' },
    revert: { label: 'Revert', tone: 'error' },
    promote: { label: 'Promote', tone: 'success' },
  };
  const m = map[kind] ?? { label: kind, tone: 'neutral' as const };
  return <Badge variant={m.tone} label={m.label} />;
}
