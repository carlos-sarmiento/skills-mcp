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

  const idInvalid = id !== '' && !ID_PATTERN.test(id);

  const save = async () => {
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
      <VStack gap={4}>
        <ErrorBanner error={error} />
        <TextInput
          label="ID"
          value={id}
          onChange={setId}
          isReadOnly={editing}
          description="Lowercase letters, digits and dashes. Skill keys start with it."
          status={idInvalid ? { type: 'error', message: 'Use lowercase letters, digits and dashes.' } : undefined}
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
          <TextInput label="Branch" value={branch} onChange={setBranch} />
          <TextInput label="Folder" value={subdir} onChange={setSubdir} isOptional description="Only look for skills here." />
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
          <Button
            variant="primary"
            label={editing ? 'Save' : 'Add source'}
            isLoading={saving}
            isDisabled={!id || idInvalid || !url}
            onClick={() => void save()}
          />
        </HStack>
      </VStack>
    </Dialog>
  );
}
