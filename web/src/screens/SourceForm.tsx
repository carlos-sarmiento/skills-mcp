import { useEffect, useState } from 'react';
import { Dialog, DialogHeader } from '@astryxdesign/core/Dialog';
import { VStack, HStack } from '@astryxdesign/core/Layout';
import { TextInput } from '@astryxdesign/core/TextInput';
import { Selector } from '@astryxdesign/core/Selector';
import { CheckboxInput } from '@astryxdesign/core/CheckboxInput';
import { Button } from '@astryxdesign/core/Button';
import { api, errorMessage, type Source, type SourceInput, type SourceKind } from '../api';
import { ErrorBanner } from '../components/ErrorBanner';

const KINDS: { value: SourceKind; label: string }[] = [
  { value: 'internal', label: 'Internal (git.example.com)' },
  { value: 'github', label: 'GitHub (scanned before use)' },
];

export const ID_PATTERN = /^[a-z0-9][a-z0-9-]{0,47}$/;
// Same rules as idRe, branchRe and validate in internal/engine/engine.go.
const BRANCH_PATTERN = /^[A-Za-z0-9._/-]{1,200}$/;

// idProblem says exactly what is wrong with a source ID, or null.
export function idProblem(raw: string): string | null {
  const id = raw.trim();
  if (id === '') return null;
  if (id.length > 48) return `Use at most 48 characters (this has ${id.length}).`;
  if (/[^a-z0-9-]/.test(id)) return /[A-Z]/.test(id) ? 'Use lowercase letters only.' : 'Use only lowercase letters, digits and dashes.';
  if (id.startsWith('-')) return 'Start with a letter or digit, not a dash.';
  return null;
}

export function branchProblem(raw: string): string | null {
  const b = raw.trim();
  if (b === '') return null;
  if (b.length > 200) return 'Use at most 200 characters.';
  if (!BRANCH_PATTERN.test(b)) return 'Use letters, digits, dots, dashes, underscores and slashes.';
  if (b.startsWith('-')) return 'Start with something other than a dash.';
  if (b.includes('..')) return 'Do not use two dots in a row.';
  return null;
}

export function subdirProblem(raw: string): string | null {
  const s = raw.trim();
  if (s.startsWith('-') || s.includes('..')) return 'Use a folder inside the repository: no "..", and no leading dash.';
  return null;
}

// canSave mirrors what the server checks first, on trimmed values, so Enter
// and the button share one guard.
export function canSave(form: { id: string; url: string; branch: string; subdir?: string }): boolean {
  return (
    form.id.trim() !== '' &&
    idProblem(form.id) === null &&
    form.url.trim() !== '' &&
    branchProblem(form.branch) === null &&
    subdirProblem(form.subdir ?? '') === null
  );
}

// buildInput turns the form into the API body. Editing never sends kind; an
// empty token keeps the stored one unless removeToken is set.
export function buildInput(
  form: { id: string; kind: SourceKind; url: string; branch: string; subdir: string; token: string; removeToken: boolean },
  editing: boolean,
): SourceInput {
  const input: SourceInput = { id: form.id.trim(), url: form.url.trim(), branch: form.branch.trim() || 'main' };
  if (form.subdir.trim()) input.subdir = form.subdir.trim();
  if (!editing) input.kind = form.kind;
  if (form.removeToken) input.token = '';
  else if (form.token) input.token = form.token;
  return input;
}

export function SourceForm({
  isOpen,
  source,
  onClose,
  onSaved,
}: {
  isOpen: boolean;
  source: Source | null;
  onClose: () => void;
  onSaved: (s: Source) => void;
}) {
  const editing = source !== null;
  const [id, setId] = useState('');
  const [kind, setKind] = useState<SourceKind>('internal');
  const [url, setUrl] = useState('');
  const [branch, setBranch] = useState('main');
  const [subdir, setSubdir] = useState('');
  const [token, setToken] = useState('');
  const [removeToken, setRemoveToken] = useState(false);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    if (!isOpen) return;
    setId(source?.id ?? '');
    setKind(source?.kind ?? 'internal');
    setUrl(source?.url ?? '');
    setBranch(source?.branch ?? 'main');
    setSubdir(source?.subdir ?? '');
    setToken('');
    setRemoveToken(false);
    setError(null);
  }, [isOpen, source]);

  const idError = editing ? null : idProblem(id);
  const branchError = branchProblem(branch);
  const subdirError = subdirProblem(subdir);
  const ready = canSave({ id, url, branch, subdir });

  const save = async () => {
    if (!ready || saving) return;
    setSaving(true);
    setError(null);
    try {
      const input = buildInput({ id, kind, url, branch, subdir, token, removeToken }, editing);
      const saved = editing ? await api.updateSource(source.id, input) : await api.addSource(input);
      onSaved(saved);
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setSaving(false);
    }
  };

  return (
    <Dialog isOpen={isOpen} onOpenChange={(open) => !open && onClose()} purpose="form" width={560}>
      <DialogHeader title={editing ? `Edit ${source.id}` : 'Add a source'} />
      <form
        onSubmit={(e) => {
          e.preventDefault();
          void save();
        }}
      >
      <VStack gap={4}>
        <ErrorBanner error={error} />
        <TextInput
          label="ID"
          value={id}
          onChange={setId}
          isReadOnly={editing}
          description="1 to 48 lowercase letters, digits and dashes, starting with a letter or digit. Skill keys start with it."
          status={idError ? { type: 'error', message: idError } : undefined}
          isRequired
        />
        {!editing && (
          <Selector
            label="Where it lives"
            options={KINDS.map((k) => ({ value: k.value, label: k.label }))}
            value={kind}
            onChange={(v) => setKind(v as SourceKind)}
          />
        )}
        <TextInput
          label="Repository URL"
          value={url}
          onChange={setUrl}
          placeholder={kind === 'github' ? 'https://github.com/OWNER/REPO.git' : 'https://git.example.com/OWNER/REPO.git'}
          isRequired
        />
        <HStack gap={3} wrap="wrap">
          <TextInput
            label="Branch"
            value={branch}
            onChange={setBranch}
            placeholder="main"
            status={branchError ? { type: 'error', message: branchError } : undefined}
          />
          <TextInput
            label="Folder"
            value={subdir}
            onChange={setSubdir}
            isOptional
            description="Only look for skills here."
            status={subdirError ? { type: 'error', message: subdirError } : undefined}
          />
        </HStack>
        <TextInput
          type="password"
          label="Read token"
          value={token}
          onChange={setToken}
          isOptional
          isDisabled={removeToken}
          description={
            editing && source.has_token
              ? 'A token is saved. Leave this empty to keep it.'
              : 'Only for private repositories.'
          }
        />
        {editing && source.has_token && (
          <CheckboxInput label="Remove the saved token" value={removeToken} onChange={setRemoveToken} />
        )}
        <HStack gap={2} hAlign="end">
          <Button variant="secondary" label="Cancel" onClick={onClose} />
          <Button variant="primary" type="submit" label={editing ? 'Save' : 'Add source'} isLoading={saving} isDisabled={!ready} />
        </HStack>
      </VStack>
      </form>
    </Dialog>
  );
}
