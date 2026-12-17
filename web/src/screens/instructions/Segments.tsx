// Shared segments: the library of text one or more agents share.
// The list says how much each is used; the editor shows who follows it, who
// forked it and how far behind those forks are. Archiving is refused while a
// composition still references the segment (D21), so the answer names the
// compositions instead of just failing.
import { useCallback, useEffect, useMemo, useState } from 'react';
import { VStack, HStack } from '@astryxdesign/core/Layout';
import { Heading, Text } from '@astryxdesign/core/Text';
import { Badge } from '@astryxdesign/core/Badge';
import { Button } from '@astryxdesign/core/Button';
import { EmptyState } from '@astryxdesign/core/EmptyState';
import { Spinner } from '@astryxdesign/core/Spinner';
import { TextInput } from '@astryxdesign/core/TextInput';
import { TextArea } from '@astryxdesign/core/TextArea';
import { Dialog, DialogHeader } from '@astryxdesign/core/Dialog';
import { Table, pixel, type TableColumn } from '@astryxdesign/core/Table';
import { instructionsApi, type InstructionConfig, type SegmentDetail, type SegmentRow } from '../../instructionsApi';
import { errorMessage } from '../../api';
import { ErrorBanner } from '../../components/ErrorBanner';
import { CardList } from '../../components/CardList';
import { useNarrow } from '../../media';
import { SizeBar } from './shared';
import { absoluteTime, relativeTime } from '../../format';

type Row = SegmentRow & Record<string, unknown>;

const PAGE = 50;

// segmentIdOk checks the id against the pattern the server published, so a
// person finds out before the save rather than after.
export function segmentIdOk(id: string, pattern: string): boolean {
  if (!pattern) return true;
  try {
    return new RegExp(pattern).test(id);
  } catch {
    return true;
  }
}

// usageLine is the list's usage text: plain followers and forks are counted
// separately on purpose, since a fork is not following (D19).
export function usageLine(r: SegmentRow): string {
  const refs = r.references === 1 ? '1 composition' : r.references + ' compositions';
  return r.overrides > 0 ? 'used by ' + r.references + ' · ' + r.overrides + ' override' + (r.overrides === 1 ? '' : 's') : refs;
}

export function Segments({ config }: { config: InstructionConfig }) {
  const [rows, setRows] = useState<SegmentRow[] | null>(null);
  const [cursor, setCursor] = useState<string | undefined>();
  const [error, setError] = useState<string | null>(null);
  const [openId, setOpenId] = useState<string | null>(null);
  const [creating, setCreating] = useState(false);
  const [reload, setReload] = useState(0);
  const narrow = useNarrow();

  const load = useCallback(() => {
    instructionsApi.segments(PAGE).then((p) => {
      setRows(p.items);
      setCursor(p.next_cursor);
    }, (e) => setError(errorMessage(e)));
  }, []);
  useEffect(load, [load, reload]);

  const columns: TableColumn<Row>[] = [
    { key: 'title', header: 'Segment', width: pixel(280), renderCell: (r) => (
      <VStack gap={0}>
        <Text weight="semibold">{r.title}</Text>
        <Text type="supporting" color="secondary">{r.id} · rev {r.rev}</Text>
      </VStack>
    ) },
    { key: 'usage', header: 'Used by', width: pixel(200), renderCell: (r) => <Text type="supporting">{usageLine(r)}</Text> },
    { key: 'size', header: 'Size', width: pixel(100), renderCell: (r) => <Text type="supporting" color="secondary">{r.size.toLocaleString('en-US')} bytes</Text> },
    { key: 'updated', header: 'Updated', width: pixel(110), renderCell: (r) => <span title={absoluteTime(r.created_at)}><Text type="supporting" color="secondary">{relativeTime(r.created_at)}</Text></span> },
    { key: 'state', header: '', width: pixel(110), renderCell: (r) => (r.archived ? <Badge variant="neutral" label="Archived" /> : r.global ? <Badge variant="info" label="Every agent" /> : null) },
    { key: 'actions', header: '', renderCell: (r) => (
      <Button label={'Open ' + r.title} size="sm" variant="secondary" onClick={() => setOpenId(r.id)} />
    ) },
  ];

  const more = () => {
    if (!cursor) return;
    instructionsApi.segments(PAGE, cursor).then((p) => {
      setRows((prev) => [...(prev ?? []), ...p.items]);
      setCursor(p.next_cursor);
    }, (e) => setError(errorMessage(e)));
  };

  return (
    <VStack gap={4}>
      <HStack gap={3} wrap="wrap" align="end">
        <div style={{ flex: '1 1 18rem', minWidth: 0 }}>
          <Heading level={2}>Shared segments</Heading>
          <Text color="secondary">One piece of text, edited in a single place. Every composition that references it gets the change.</Text>
        </div>
        <Button label="New segment" variant="primary" onClick={() => setCreating(true)} />
      </HStack>
      <ErrorBanner error={error} onDismiss={() => setError(null)} onRetry={load} />
      {rows && rows.length === 0 && (
        <EmptyState title="No segments yet"
          description="Promote an agent's own text, or make a block that two agents both carry into a segment." />
      )}
      {rows && rows.length > 0 && (
        narrow
          ? <CardList rows={rows} columns={columns} rowKey={(r) => r.id} label="Segments" inline={['state']} />
          : <Table data={rows} columns={columns} idKey="id" density="compact" dividers="rows" textOverflow="wrap" />
      )}
      {rows && cursor && <div><Button label="Show more" variant="secondary" onClick={more} /></div>}
      {creating && (
        <SegmentDialog config={config} onDone={() => { setCreating(false); setReload((n) => n + 1); }}
          onCancel={() => setCreating(false)} />
      )}
      {openId && (
        <SegmentDetailPanel config={config} id={openId}
          onClose={() => setOpenId(null)}
          onChanged={() => { setOpenId(null); setReload((n) => n + 1); }} />
      )}
    </VStack>
  );
}

// SegmentDialog creates a segment. The same dialog edits one, which is why the
// body and title start from the segment passed in.
export function SegmentDialog({ config, existing, onDone, onCancel }: {
  config: InstructionConfig;
  existing?: SegmentDetail;
  onDone: () => void;
  onCancel: () => void;
}) {
  const [id, setId] = useState(existing?.id ?? '');
  const [title, setTitle] = useState(existing?.title ?? '');
  const [body, setBody] = useState(existing?.body ?? '');
  const [error, setError] = useState<string | null>(null);
  const [saving, setSaving] = useState(false);

  const idError = !existing && id && !segmentIdOk(id, config.segment_id_pattern)
    ? 'Use lowercase letters, digits and dashes, starting with a letter or digit, 2 to 48 characters.' : undefined;
  const tooBig = body.length > config.body_max;

  const save = async () => {
    setSaving(true);
    setError(null);
    try {
      if (existing) await instructionsApi.updateSegment(existing.id, existing.rev, title.trim(), body);
      else await instructionsApi.createSegment(id.trim(), title.trim(), body);
      onDone();
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setSaving(false);
    }
  };

  return (
    <Dialog isOpen onOpenChange={(o) => !o && onCancel()} purpose="form" width={720}>
      <DialogHeader title={existing ? 'Edit ' + existing.id : 'New segment'} />
      <VStack gap={4}>
        <ErrorBanner error={error} />
        {!existing && (
          <TextInput label="ID" value={id} onChange={setId} isRequired
            description="What compositions call it. It cannot be renamed afterwards."
            status={idError ? { type: 'error', message: idError } : undefined} />
        )}
        <TextInput label="Title" value={title} onChange={setTitle} isRequired
          description={'Shown in every composition that uses it. At most ' + config.title_max + ' characters.'} />
        <TextArea label="Body" value={body} onChange={setBody} rows={14} isRequired
          description="Markdown, exactly as an agent should read it."
          status={tooBig ? { type: 'error', message: 'This is ' + body.length.toLocaleString('en-US') + ' bytes; a body is limited to ' + config.body_max.toLocaleString('en-US') + '.' } : undefined} />
        <SizeBar size={body.length} limit={config.body_max} warn={config.body_max} unit="utf8_bytes" />
        <HStack gap={2} wrap="wrap">
          <Button label={existing ? 'Save' : 'Create'} variant="primary" isLoading={saving}
            isDisabled={saving || !title.trim() || !body.trim() || Boolean(idError) || tooBig || (!existing && !id.trim())}
            onClick={() => void save()} />
          <Button label="Cancel" variant="secondary" onClick={onCancel} />
        </HStack>
      </VStack>
    </Dialog>
  );
}

// SegmentDetailPanel is the segment's own page: body, usage, revisions and the
// overrides that forked from it.
function SegmentDetailPanel({ config, id, onClose, onChanged }: {
  config: InstructionConfig;
  id: string;
  onClose: () => void;
  onChanged: () => void;
}) {
  const [detail, setDetail] = useState<SegmentDetail | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [editing, setEditing] = useState(false);
  const [shownRev, setShownRev] = useState<number | null>(null);

  const load = useCallback(() => {
    instructionsApi.segment(id).then(setDetail, (e) => setError(errorMessage(e)));
  }, [id]);
  useEffect(load, [load]);

  const act = async (fn: () => Promise<unknown>) => {
    setBusy(true);
    setError(null);
    try {
      await fn();
      load();
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setBusy(false);
    }
  };

  const shown = useMemo(() => {
    if (!detail) return null;
    if (shownRev === null) return { rev: detail.rev, body: detail.body, author: '', promoted_from: '' };
    const r = detail.revisions.find((x) => x.rev === shownRev);
    return r ? { rev: r.rev, body: r.body, author: r.author, promoted_from: r.promoted_from } : null;
  }, [detail, shownRev]);

  if (!detail && !error) return <Spinner label={'Loading ' + id} />;

  return (
    <Dialog isOpen onOpenChange={(o) => !o && onClose()} purpose="info" width={860} maxHeight="90vh">
      <DialogHeader title={detail ? detail.title : id} />
      <VStack gap={4}>
        <ErrorBanner error={error} onDismiss={() => setError(null)} onRetry={load} />
        {detail && (
          <>
            <HStack gap={2} wrap="wrap" align="center">
              <Text weight="semibold">{detail.id}</Text>
              <Badge variant="neutral" label={'revision ' + detail.rev} />
              {detail.archived && <Badge variant="warning" label="Archived" />}
              {detail.global && <Badge variant="info" label="Every agent" />}
              <Text type="supporting" color="secondary">
                used by {detail.references} composition{detail.references === 1 ? '' : 's'} · {detail.override_count} override{detail.override_count === 1 ? '' : 's'}
              </Text>
            </HStack>
            <HStack gap={2} wrap="wrap">
              <Button label="Edit" size="sm" variant="secondary" onClick={() => setEditing(true)} />
              {detail.archived ? (
                <Button label="Unarchive" size="sm" variant="secondary" isLoading={busy}
                  onClick={() => void act(() => instructionsApi.unarchiveSegment(detail.id, detail.rev))} />
              ) : (
                <Button label="Archive" size="sm" variant="secondary" isLoading={busy}
                  isDisabled={busy || detail.references > 0}
                  onClick={() => void act(() => instructionsApi.archiveSegment(detail.id, detail.rev))}
                  tooltip={detail.references > 0 ? 'Still referenced by ' + detail.references + ' composition(s). Remove it there first.' : 'Archive it. A composition cannot reference an archived segment.'} />
              )}
              <Button label="Close" size="sm" variant="secondary" onClick={onClose} />
            </HStack>
            <SizeBar size={detail.size} limit={config.body_max} warn={config.body_max} unit="utf8_bytes" />

            <VStack gap={1}>
              <Text weight="semibold">Text</Text>
              {shown ? (
                <>
                  <Text type="supporting" color="secondary">
                    revision {shown.rev}{shown.author ? ' · ' + shown.author : ''}{shown.promoted_from ? ' · promoted from ' + shown.promoted_from : ''}
                  </Text>
                  <pre className="file-text">{shown.body}</pre>
                </>
              ) : (
                <Text color="secondary">That revision is no longer listed.</Text>
              )}
            </VStack>

            <VStack gap={2}>
              <Text weight="semibold">Followers</Text>
              {detail.followers.length === 0
                ? <Text color="secondary">No composition references it plainly. Editing it disturbs nobody.</Text>
                : <ul className="row-list" aria-label="Compositions that follow this segment">
                    {detail.followers.map((f) => (
                      <li key={f.agent + '/' + f.doc}>
                        <Text weight="medium">{f.agent}</Text>
                        <Badge variant="neutral" label={f.doc} />
                        <Text type="supporting" color="secondary">composition revision {f.comp_rev}{f.managed ? ' · managed' : ''}</Text>
                      </li>
                    ))}
                  </ul>}
            </VStack>

            <VStack gap={2}>
              <Text weight="semibold">Overrides</Text>
              {detail.overrides.length === 0
                ? <Text color="secondary">Nobody has forked it. Every agent that uses it gets this text.</Text>
                : <ul className="row-list" aria-label="Overrides of this segment">
                    {detail.overrides.map((o) => (
                      <li key={o.agent + '/' + o.doc}>
                        <Text weight="medium">{o.agent}</Text>
                        <HStack gap={2} wrap="wrap">
                          <Badge variant="neutral" label={o.doc} />
                          <Badge variant={o.drift > 0 ? 'warning' : 'success'}
                            label={o.drift > 0 ? o.drift + ' revision' + (o.drift === 1 ? '' : 's') + ' behind' : 'up to date'} />
                          {o.managed && <Badge variant="info" label="Managed" />}
                        </HStack>
                        <Text type="supporting" color="secondary">forked at revision {o.fork_rev} · {o.size.toLocaleString('en-US')} bytes</Text>
                      </li>
                    ))}
                  </ul>}
            </VStack>

            <VStack gap={2}>
              <Text weight="semibold">Revisions</Text>
              <ul className="revision-list" aria-label="Revisions of this segment">
                {detail.revisions.map((r) => (
                  <li key={r.rev}>
                    <button type="button" className={'revision-pick' + (shownRev === r.rev || (shownRev === null && r.rev === detail.rev) ? ' is-current' : '')}
                      onClick={() => setShownRev(r.rev)}>
                      <span className="revision-no">{r.rev}</span>
                      <span className="revision-who">{r.author}</span>
                      <span className="revision-when" title={absoluteTime(r.created_at)}>{relativeTime(r.created_at)}</span>
                      {r.promoted_from && <Badge variant="success" label={'from ' + r.promoted_from} />}
                    </button>
                  </li>
                ))}
              </ul>
            </VStack>
          </>
        )}
        {editing && detail && (
          <SegmentDialog config={config} existing={detail}
            onDone={onChanged} onCancel={() => setEditing(false)} />
        )}
      </VStack>
    </Dialog>
  );
}
