import { beforeAll, describe, expect, it, vi } from 'vitest';
import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { Theme } from '@astryxdesign/core/theme';
import { neutralTheme } from '@astryxdesign/theme-neutral/built';
import { SourceForm, branchProblem, canSave, idProblem, subdirProblem } from './SourceForm';
import { mockFetch } from '../test/fetch';

// jsdom has no modal dialogs.
beforeAll(() => {
  const proto = HTMLDialogElement.prototype as HTMLDialogElement & { showModal: () => void; close: () => void };
  proto.showModal ??= function (this: HTMLDialogElement) { this.setAttribute('open', ''); };
  proto.close ??= function (this: HTMLDialogElement) { this.removeAttribute('open'); };
});

describe('source form rules', () => {
  it('says exactly what is wrong with an ID', () => {
    expect(idProblem('kit')).toBeNull();
    expect(idProblem('  kit  ')).toBeNull();
    expect(idProblem('a'.repeat(48))).toBeNull();
    expect(idProblem('a'.repeat(49))).toBe('Use at most 48 characters (this has 49).');
    expect(idProblem('Kit')).toBe('Use lowercase letters only.');
    expect(idProblem('my_kit')).toBe('Use only lowercase letters, digits and dashes.');
    expect(idProblem('-kit')).toBe('Start with a letter or digit, not a dash.');
  });
  it('checks the branch like the server', () => {
    expect(branchProblem('')).toBeNull();
    expect(branchProblem('release/2026.11')).toBeNull();
    expect(branchProblem('my branch')).toMatch(/letters, digits/);
    // engine.validate also rejects these, which branchRe alone allows.
    expect(branchProblem('-main')).toBe('Start with something other than a dash.');
    expect(branchProblem('a..b')).toBe('Do not use two dots in a row.');
    expect(branchProblem('v1.2/x')).toBeNull();
  });
  it('keeps the folder inside the repository like the server', () => {
    expect(subdirProblem('')).toBeNull();
    expect(subdirProblem('skills/public')).toBeNull();
    expect(subdirProblem('../etc')).not.toBeNull();
    expect(subdirProblem('-x')).not.toBeNull();
    expect(canSave({ id: 'kit', url: 'https://x/y.git', branch: 'main', subdir: '../x' })).toBe(false);
  });
  it('does not accept a URL of spaces', () => {
    expect(canSave({ id: 'kit', url: '   ', branch: 'main' })).toBe(false);
    expect(canSave({ id: 'kit', url: 'https://x/y.git', branch: '' })).toBe(true);
    expect(canSave({ id: 'kit', url: 'https://x/y.git', branch: 'a b' })).toBe(false);
  });
});

describe('SourceForm', () => {
  it('submits with Enter, sending trimmed values', async () => {
    let body: unknown = null;
    mockFetch({
      'POST /api/sources': (b) => {
        body = b;
        return { json: { id: 'kit', kind: 'internal', url: 'https://x/y.git', branch: 'main', status: 'never_synced', skills: 0, has_token: false } };
      },
    });
    const onSaved = vi.fn();
    render(
      <Theme theme={neutralTheme} mode="light">
        <SourceForm isOpen source={null} onClose={() => undefined} onSaved={onSaved} />
      </Theme>,
    );
    const user = userEvent.setup();
    await user.type(screen.getByRole('textbox', { name: /^ID/ }), ' kit ');
    await user.type(screen.getByRole('textbox', { name: /Repository URL/ }), '  https://x/y.git{Enter}');
    await waitFor(() => expect(onSaved).toHaveBeenCalled());
    expect(body).toMatchObject({ id: 'kit', url: 'https://x/y.git', branch: 'main' });
  });

  it('does not add a source while the URL is only spaces, by button or Enter', async () => {
    const calls = mockFetch({});
    render(
      <Theme theme={neutralTheme} mode="light">
        <SourceForm isOpen source={null} onClose={() => undefined} onSaved={() => undefined} />
      </Theme>,
    );
    const user = userEvent.setup();
    await user.type(screen.getByRole('textbox', { name: /^ID/ }), 'kit');
    await user.type(screen.getByRole('textbox', { name: /Repository URL/ }), '   {Enter}');
    // Astryx disables with aria-disabled and cancels the click (and so the
    // form's implicit submit); save() also refuses, as a second guard.
    await user.click(screen.getByRole('button', { name: 'Add source' }));
    expect(screen.getByRole('button', { name: 'Add source' })).toHaveAttribute('aria-disabled', 'true');
    expect(calls.filter((c) => c.method === 'POST')).toHaveLength(0);
  });
});
