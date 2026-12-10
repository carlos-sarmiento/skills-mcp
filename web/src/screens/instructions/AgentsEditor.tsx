// The instruction editor: one agent's four composed files, built
// from shared segments and its own blocks. The rules the screen exists to make
// visible:
//   - a segment row shows the shared text and, for a fork, how far behind it is
//     (D19), with Promote and Discard beside it;
//   - the item order is the render order, so it is drag-reorderable;
//   - the preview is what the server would write, on a 400 ms debounce, and it
//     never writes anything;
//   - Save carries a required note (D14) and the heads this view was based on,
//     so a stale save answers 409 (D18) and Reload brings the current heads
//     rather than guessing.
import { useCallback, useEffect, useMemo, useState } from 'react';
import { VStack, HStack } from '@astryxdesign/core/Layout';
import { Heading, Text } from '@astryxdesign/core/Text';
import { Badge } from '@astryxdesign/core/Badge';
import { Button } from '@astryxdesign/core/Button';
import { Card } from '@astryxdesign/core/Card';
import { Banner } from '@astryxdesign/core/Banner';
import { EmptyState } from '@astryxdesign/core/EmptyState';
import { Spinner } from '@astryxdesign/core/Spinner';
import { TextInput } from '@astryxdesign/core/TextInput';
import { TextArea } from '@astryxdesign/core/TextArea';
import { Selector } from '@astryxdesign/core/Selector';
import { TabList, Tab } from '@astryxdesign/core/TabList';
import { List, ListItem } from '@astryxdesign/core/List';
import { Dialog, DialogHeader } from '@astryxdesign/core/Dialog';
// createReorderable comes from the package root: the subpath map exposes the
// List pieces but not the reorder factory itself.
import { createReorderable } from '@astryxdesign/core';
import { instructionsApi, type Composition, type Doc, type EnrichedItem, type InstructionConfig, type Item, type PreviewResult, type SegmentRow } from '../../instructionsApi';
import { ApiError, ConflictError, errorMessage, isConflict } from '../../api';
import { ErrorBanner } from '../../components/ErrorBanner';
import { SizeBar, docLabel, useDebounced } from './shared';
import { api } from '../../api';
import { splitAgent } from '../../format';
import { AgentOverview } from './Overview';

// keyOf identifies an item in the list. A segment or override is unique by its
// segment id (ValidateItems refuses a second reference), a block by its id.
export function keyOf(it: Item): string {
  return it.kind === 'block' ? 'block:' + it.id : it.kind + ':' + it.segment;
}

// draftFrom turns the server's items into editable ones. A plain segment
// reference keeps no body of its own: the shared text is what renders.
export function draftOf(items: EnrichedItem[]): Item[] {
  return items.map((it) => {
    if (it.kind === 'block') return { kind: 'block', id: it.id, title: it.title ?? '', body: it.body ?? '' };
    if (it.kind === 'override') return { kind: 'override', segment: it.segment, body: it.body ?? '', fork_rev: it.fork_rev };
    return { kind: 'segment', segment: it.segment };
  });
}

// moveItem applies a committed drag: the item goes to the position the list
// reports, in the full order.
export function moveItem(items: Item[], key: string, to: number): Item[] {
  const from = items.findIndex((it) => keyOf(it) === key);
  if (from < 0) return items;
  const out = items.slice();
  const [moved] = out.splice(from, 1);
  const target = Math.max(0, Math.min(out.length, to > from ? to - 1 : to));
  out.splice(target, 0, moved);
  return out;
}

// newBlockId is a UUIDv7 the server will accept. The store validates the
// version and variant bits, so a random id is not enough: the browser has no
// UUIDv7, so a new block gets its id from an import or from here, where the
// version nibble and variant bits are set the way 5.3 requires.
export function newBlockId(now = Date.now()): string {
  const hex = (n: number) => Math.floor(Math.random() * 16 ** n).toString(16).padStart(n, '0');
  const time = now.toString(16).padStart(12, '0');
  return (
    time.slice(0, 8) + '-' + time.slice(8, 12) + '-7' + hex(3) + '-' +
    ((8 + Math.floor(Math.random() * 4)).toString(16) + hex(3)) + '-' + hex(12)
  );
}

export function AgentsEditor({ config }: { config: InstructionConfig }) {
  const [agents, setAgents] = useState<string[]>([]);
  const [agent, setAgent] = useState('');
  const [doc, setDoc] = useState<Doc>('agents');
  const [comp, setComp] = useState<Composition | null>(null);
  const [items, setItems] = useState<Item[]>([]);
  const [baseRev, setBaseRev] = useState(0);
  const [dirty, setDirty] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [conflict, setConflict] = useState<ConflictError | null>(null);
  const [preview, setPreview] = useState<PreviewResult | null>(null);
  const [loading, setLoading] = useState(true);
  const [note, setNote] = useState('');
  const [saving, setSaving] = useState(false);
  const [editingKey, setEditingKey] = useState<string | null>(null);
  const [dialog, setDialog] = useState<null | { kind: 'segment' } | { kind: 'block' } | { kind: 'shared'; item: EnrichedItem } | { kind: 'diff'; item: EnrichedItem }>(null);

  useEffect(() => {
    api.agents().then((a) => {
      // Only base agents have composed files: the composition routes take an id
      // without "@", so an Ilekun profile has no files of its own and would
      // only answer 400. The list is one entry per agent.
      const seen = new Set<string>();
      const list: string[] = [];
      for (const x of a) {
        const { profile } = splitAgent(x.id);
        if (profile) continue;
        if (!seen.has(x.id)) { seen.add(x.id); list.push(x.id); }
      }
      setAgents(list);
      if (list.length && !seen.has(agent)) setAgent(list[0]);
    }, (e) => setError(errorMessage(e)));
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const load = useCallback(() => {
    if (!agent) return;
    setLoading(true);
    setConflict(null);
    setError(null);
    instructionsApi.composition(agent, doc).then((c) => {
      setComp(c);
      setItems(draftOf(c.items));
      setBaseRev(c.comp_rev);
      setDirty(false);
      setNote('');
      setLoading(false);
    }, (e) => {
      // A composition that does not exist yet is not an error: it is an agent
      // whose file has never been composed. Start from nothing at rev 0.
      if (e instanceof ApiError && e.status === 404) {
        setComp(null);
        setItems([]);
        setBaseRev(0);
        setDirty(false);
        setPreview(null);
        setLoading(false);
        return;
      }
      setError(errorMessage(e));
      setLoading(false);
    });
  }, [agent, doc]);
  useEffect(load, [load]);

  // The preview costs a render on the server, so it runs 400 ms after typing
  // stops and never on every keystroke.
  const askPreview = useDebounced((its: Item[]) => {
    if (!agent) return;
    instructionsApi.preview(agent, doc, its).then(setPreview, () => setPreview(null));
  }, 400);

  const change = (next: Item[]) => {
    setItems(next);
    setDirty(true);
    askPreview(next);
  };

  const reorderable = useMemo(
    () => createReorderable({ onReorder: ({ key, to }: { key: string | number; to: number }) => change(moveItem(items, String(key), to)) }),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [items],
  );

  const save = async () => {
    if (!agent) return;
    setSaving(true);
    setConflict(null);
    setError(null);
    try {
      await instructionsApi.save(agent, doc, baseRev, items, note.trim());
      setNote('');
      await load();
    } catch (e) {
      if (isConflict(e)) setConflict(e);
      else setError(errorMessage(e));
    } finally {
      setSaving(false);
    }
  };

  // act runs a mutation that the server applies immediately, then reloads so the
  // screen shows the heads the write actually produced.
  const act = async (fn: () => Promise<unknown>) => {
    setError(null);
    try {
      await fn();
      await load();
    } catch (e) {
      if (isConflict(e)) setConflict(e);
      else setError(errorMessage(e));
    }
  };

  const limits = config.docs[doc];
  const size = preview?.size ?? comp?.render.size ?? 0;

  return (
    <VStack gap={4}>
      <HStack gap={3} wrap="wrap" align="end">
        <div style={{ flex: '1 1 16rem', minWidth: 0 }}>
          <Heading level={2}>Composed files</Heading>
          <Text color="secondary">Segments shared with other agents, and blocks that belong to this one. The order here is the order in the file.</Text>
        </div>
        <Selector label="Agent" options={agents.map((a) => ({ value: a, label: a }))} value={agent || null} hasClear
          onChange={(v) => setAgent(v ? String(v) : '')} width="14rem" />
      </HStack>

      <AgentOverview selected={agent} onPick={(a) => { setAgent(a); setDirty(false); }} />

      <TabList value={doc} onChange={(v) => setDoc(v as Doc)} hasDivider role="tablist">
        {config.doc_order.map((d) => <Tab key={d} value={d} label={docLabel(d)} panelId="composition-panel" />)}
      </TabList>

      <ErrorBanner error={error} onDismiss={() => setError(null)} onRetry={load} />

      {/* One panel per tab strip: the tabs swap the document in place. */}
      <div id="composition-panel" role="tabpanel" tabIndex={-1}>

      {conflict && (
        <Banner status="warning" title="This changed since you opened it" isDismissable onDismiss={() => setConflict(null)}
          description={'Someone else saved while you were editing. ' + conflict.message + ' Reload to start from the current text; your unsaved changes will be lost.'}
          endContent={<Button label="Reload" variant="primary" onClick={load} />} />
      )}

      {!agent && !loading && <EmptyState title="No agents yet" description="An agent has to connect once before its files can be composed." />}

      {agent && loading && <Spinner label={'Loading ' + agent + '/' + docLabel(doc)} />}

      {agent && !loading && (
        <>
          <HStack gap={2} wrap="wrap" align="center">
            {comp?.managed
              ? <Badge variant="info" label="Managed: this agent only gets composed text" />
              : <Badge variant="neutral" label="Unmanaged: its own file still counts" />}
            <Text type="supporting" color="secondary" data-testid="comp-state">
              {comp ? 'composition revision ' + comp.comp_rev : 'nothing composed yet'}
            </Text>
            <Text type="supporting" color="secondary">
              {items.length} block{items.length === 1 ? '' : 's'}
            </Text>
            <Text type="supporting" color="secondary">
              {comp && comp.last_read_seq > 0
                ? 'the agent last read revision ' + comp.last_read_seq
                : 'the agent has never read it'}
            </Text>
          </HStack>

          <Card padding={4}>
            <VStack gap={3}>
              <HStack gap={2} wrap="wrap" align="center">
                <Text weight="semibold">Blocks</Text>
                <Text type="supporting" color="secondary">{items.length} of {items.length}</Text>
              </HStack>
              {items.length === 0 ? (
                <EmptyState title="Nothing in this file yet"
                  description="Add a shared segment, or write a block that only this agent gets." />
              ) : (
                <List reorderable={reorderable} hasDividers aria-label="Blocks in this file">
                  {items.map((it, i) => {
                    const key = keyOf(it);
                    const enriched = comp?.items[i];
                    const isOverride = it.kind === 'override';
                    const drift = isOverride ? (enriched?.drift ?? 0) : 0;
                    const sharedMoved = isOverride && drift > 0;
                    return (
                      <ListItem key={key} itemKey={key} align="start"
                        label={
                          <HStack gap={2} wrap="wrap" align="center">
                            <Text weight="medium">{titleOf(it, enriched)}</Text>
                            <Badge variant={it.kind === 'block' ? 'neutral' : sharedMoved ? 'warning' : 'success'}
                              label={it.kind === 'block' ? 'Own block' : isOverride ? (sharedMoved ? 'Forked ' + drift + ' behind' : 'Forked, up to date') : 'Shared'} />
                            {it.kind !== 'block' && enriched?.shared_rev ? <Text type="supporting" color="secondary">segment rev {enriched.shared_rev}</Text> : null}
                          </HStack>
                        }
                        description={editingKey === key && it.kind === 'block' ? (
                          <VStack gap={2} style={{ width: '100%' }}>
                            <TextInput label="Title" value={it.title}
                              onChange={(v) => change(items.map((x) => keyOf(x) === key && x.kind === 'block' ? { ...x, title: v } : x))}
                              isRequired description={'Shown in the list. At most ' + config.title_max + ' characters.'} />
                            <TextArea label="Body" rows={10} value={it.body}
                              description="Markdown, exactly as the agent should read it."
                              onChange={(v) => change(items.map((x) => keyOf(x) === key && x.kind === 'block' ? { ...x, body: v } : x))}
                              status={it.body.length > config.body_max
                                ? { type: 'error', message: 'A body is limited to ' + config.body_max.toLocaleString('en-US') + ' bytes.' } : undefined} />
                          </VStack>
                        ) : (
                          <Text type="supporting" color="secondary">
                            {sizeOf(it).toLocaleString('en-US')} bytes
                            {it.kind === 'block' ? ' · ' + it.body.split('\n').length + ' lines' : ''}
                          </Text>
                        )}
                        endContent={
                          <HStack gap={1} wrap="wrap">
                            {it.kind === 'block' && (
                              <Button label={editingKey === key ? 'Done editing' : 'Edit'} size="sm" variant="secondary"
                                onClick={() => setEditingKey(editingKey === key ? null : key)} />
                            )}
                            {it.kind === 'block' && (
                              <Button label="Make shared" size="sm" variant="secondary"
                                onClick={() => enriched && setDialog({ kind: 'shared', item: enriched })}
                                tooltip="Turn this into a shared segment that other agents can use too." />
                            )}
                            {isOverride && (
                              <Button label="Compare" size="sm" variant="secondary"
                                onClick={() => enriched && setDialog({ kind: 'diff', item: enriched })}
                                tooltip="Your text against the shared text you forked from." />
                            )}
                            {isOverride && (
                              <Button label="Promote" size="sm" variant="secondary"
                                onClick={() => void act(() => instructionsApi.promote(it.segment, agent, doc, baseRev, enriched?.shared_rev ?? 0))}
                                tooltip="Make your text the shared text, for every agent that follows this segment." />
                            )}
                            {isOverride && (
                              <Button label="Discard" size="sm" variant="secondary"
                                onClick={() => void act(() => instructionsApi.discardOverride(agent, doc, baseRev, it.segment))}
                                tooltip="Drop your fork and follow the shared text again." />
                            )}
                            <Button label={'Remove ' + titleOf(it, enriched)} size="sm" variant="secondary"
                              onClick={() => change(items.filter((x) => keyOf(x) !== key))} />
                          </HStack>
                        }
                      >
                      </ListItem>
                    );
                  })}
                </List>
              )}
              <HStack gap={2} wrap="wrap">
                <Button label="Add a segment" variant="secondary" onClick={() => setDialog({ kind: 'segment' })} />
                <Button label="Add a block" variant="secondary"
                  onClick={() => {
                    const block: Item = { kind: 'block', id: newBlockId(), title: 'New block', body: '' };
                    change([...items, block]);
                    setEditingKey(keyOf(block));
                  }} />
              </HStack>
            </VStack>
          </Card>

          <Card padding={4}>
            <VStack gap={3}>
              <VStack gap={1}>
                <Text weight="semibold">Preview</Text>
                <Text type="supporting" color="secondary">
                  What the agent's file will say, from the server. It changes nothing.
                </Text>
              </VStack>
              <SizeBar size={size} limit={limits.max} warn={limits.warn} unit={limits.unit} />
              {preview && preview.errors.length > 0 && (
                <Banner status="error" title="This will not save"
                  description={preview.errors.join(' ')} />
              )}
              {preview ? (
                <pre className="file-text" aria-label="Rendered preview">{preview.text}</pre>
              ) : (
                <Text color="secondary">Type or reorder something to see the file.</Text>
              )}
            </VStack>
          </Card>

          <Card padding={4}>
            <VStack gap={2}>
              <Text weight="semibold">Save</Text>
              <TextInput label="What changed and why" value={note} onChange={setNote} isRequired
                description={'Your reason, kept with the revision. At most ' + config.note_max + ' characters.'}
                placeholder="Cite the file and line you changed, per the shared rule."
                status={dirty && !note.trim() ? { type: 'error', message: 'A note is required before saving.' } : undefined} />
              <HStack gap={2} wrap="wrap" align="center">
                <Button label="Save" variant="primary" isLoading={saving}
                  isDisabled={!dirty || !note.trim() || note.length > config.note_max || saving}
                  onClick={() => void save()} />
                <Button label="Discard changes" variant="secondary" onClick={load} isDisabled={saving}
                  tooltip="Throw away the unsaved edits and read the current composition again." />
                {!dirty && <Text type="supporting" color="secondary">Nothing to save.</Text>}
                {dirty && <Text type="supporting" className="size-warning">{items.length} unsaved change{items.length === 1 ? '' : 's'}.</Text>}
              </HStack>
            </VStack>
          </Card>
        </>
      )}
      </div>

      {dialog?.kind === 'segment' && (
        <AddSegmentDialog config={config} taken={new Set(items.filter((i) => i.kind !== 'block').map((i) => (i as { segment: string }).segment))}
          onAdd={(id) => { change([...items, { kind: 'segment', segment: id }]); setDialog(null); }}
          onCancel={() => setDialog(null)} />
      )}
      {dialog?.kind === 'shared' && comp && (
        <MakeSharedDialog config={config} item={dialog.item}
          onDone={() => { setDialog(null); void load(); }} onCancel={() => setDialog(null)}
          run={(segment_id, title) => act(() => instructionsApi.blockToSegment(agent, doc, baseRev, blockIdOf(dialog.item), segment_id, title))} />
      )}
      {dialog?.kind === 'diff' && (
        <ForkDiffDialog item={dialog.item} onClose={() => setDialog(null)} />
      )}
    </VStack>
  );
}

function titleOf(it: Item, enriched?: EnrichedItem): string {
  if (it.kind === 'block') return it.title || 'Untitled block';
  return enriched?.title || it.segment;
}

// sizeOf is what this item contributes on its own. A plain segment reference
// carries no text of its own; the shared body is counted in the preview, which
// is the only answer that includes the header and the join rules.
function sizeOf(it: Item): number {
  if (it.kind === 'block' || it.kind === 'override') return it.body.length;
  return 0;
}

// blockIdOf reads the id a Make-shared call needs. The dialog only ever opens
// for a block, so the narrowing is the screen's, not the type's.
function blockIdOf(item: EnrichedItem): string {
  if (item.kind !== 'block') throw new Error('only a block can be made shared');
  return item.id;
}

// AddSegmentDialog picks an existing, unarchived segment to reference.
function AddSegmentDialog({ config, taken, onAdd, onCancel }: {
  config: InstructionConfig;
  taken: Set<string>;
  onAdd: (id: string) => void;
  onCancel: () => void;
}) {
  const [rows, setRows] = useState<SegmentRow[] | null>(null);
  const [pick, setPick] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  useEffect(() => {
    instructionsApi.segments(200).then((p) => setRows(p.items.filter((r) => !r.archived)), (e) => setError(errorMessage(e)));
  }, []);
  const options = (rows ?? []).filter((r) => !taken.has(r.id)).map((r) => ({ value: r.id, label: r.title + ' · ' + r.id }));
  return (
    <Dialog isOpen onOpenChange={(o) => !o && onCancel()} purpose="form" width={520}>
      <DialogHeader title="Add a shared segment" />
      <VStack gap={4}>
        <ErrorBanner error={error} />
        {!rows && !error && <Spinner label="Loading segments" />}
        {rows && options.length === 0 ? (
          <EmptyState title="No segment available"
            description="Every unarchived segment is already in this file. Make a new one on the Segments tab." />
        ) : (
          <Selector label="Segment" options={options} value={pick} hasClear
            onChange={(v) => setPick(v === null ? null : String(v))}
            description="An override you fork from this text appears here as its own row." />
        )}
        <HStack gap={2} wrap="wrap">
          <Button label="Add" variant="primary" isDisabled={!pick} onClick={() => pick && onAdd(pick)} />
          <Button label="Cancel" variant="secondary" onClick={onCancel} />
        </HStack>
        <Text type="supporting" color="secondary">{config.doc_order.length} counted documents; this file is limited to {config.docs.agents.max.toLocaleString('en-US')} bytes.</Text>
      </VStack>
    </Dialog>
  );
}

// MakeSharedDialog turns one agent's block into a shared segment: one call
// creates the segment and replaces the block with a reference (D22), so there
// is no half-done state to leave behind.
function MakeSharedDialog({ config, item, run, onDone, onCancel }: {
  config: InstructionConfig;
  item: EnrichedItem;
  run: (segment_id: string, title: string) => Promise<unknown>;
  onDone: () => void;
  onCancel: () => void;
}) {
  const suggested = (item.title || 'shared-block').toLowerCase().replace(/[^a-z0-9-]+/g, '-').replace(/^-+|-+$/g, '').slice(0, 48);
  const [id, setId] = useState(suggested || 'shared-block');
  const [title, setTitle] = useState(item.title || 'Shared block');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const idError = !segmentIdOkLocal(id, config.segment_id_pattern)
    ? 'Lowercase letters, digits and dashes, 2 to 48 characters, starting with a letter or digit.' : undefined;
  const go = async () => {
    setBusy(true);
    setError(null);
    try {
      await run(id.trim(), title.trim());
      onDone();
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setBusy(false);
    }
  };
  return (
    <Dialog isOpen onOpenChange={(o) => !o && onCancel()} purpose="form" width={560}>
      <DialogHeader title="Make this block shared" />
      <VStack gap={4}>
        <ErrorBanner error={error} />
        <TextInput label="New segment ID" value={id} onChange={setId} isRequired
          description="Other agents' compositions can then reference the same text."
          status={idError ? { type: 'error', message: idError } : undefined} />
        <TextInput label="Title" value={title} onChange={setTitle} isRequired />
        <Text type="supporting" color="secondary">This creates the segment with the block's text and leaves a reference in its place, in one step.</Text>
        <HStack gap={2} wrap="wrap">
          <Button label="Make shared" variant="primary" isLoading={busy}
            isDisabled={busy || !id.trim() || !title.trim() || Boolean(idError)} onClick={() => void go()} />
          <Button label="Cancel" variant="secondary" onClick={onCancel} />
        </HStack>
      </VStack>
    </Dialog>
  );
}

// segmentName labels a fork dialog without narrowing the union by hand.
function segmentName(item: EnrichedItem): string {
  return 'segment' in item && item.segment ? item.segment : 'its shared text';
}

// ForkDiffDialog shows an override's text against the shared text it forked
// from, which is what makes "forked 3 behind" mean something.
function ForkDiffDialog({ item, onClose }: { item: EnrichedItem; onClose: () => void }) {
  const shared = item.shared_body ?? '';
  const mine = item.kind === 'override' ? item.body : '';
  return (
    <Dialog isOpen onOpenChange={(o) => !o && onClose()} purpose="info" width={900} maxHeight="90vh">
      <DialogHeader title={'Your text against ' + (item.title ?? segmentName(item))} />
      <VStack gap={3}>
        <Text type="supporting" color="secondary">
          On the left the shared text at {item.shared_rev ? 'revision ' + item.shared_rev : 'its current revision'}; on the right what this agent has instead.
        </Text>
        <div className="side-by-side">
          <div><Text weight="semibold">Shared</Text><pre className="file-text">{shared}</pre></div>
          <div><Text weight="semibold">This agent</Text><pre className="file-text">{mine}</pre></div>
        </div>
        <Button label="Close" variant="secondary" onClick={onClose} />
      </VStack>
    </Dialog>
  );
}

function segmentIdOkLocal(id: string, pattern: string): boolean {
  if (!pattern) return true;
  try {
    return new RegExp(pattern).test(id);
  } catch {
    return true;
  }
}
