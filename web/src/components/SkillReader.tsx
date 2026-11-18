import { useEffect, useState } from 'react';
import { Drawer } from '@astryxdesign/core/Drawer';
import { VStack, HStack } from '@astryxdesign/core/Layout';
import { Heading, Text } from '@astryxdesign/core/Text';
import { Selector } from '@astryxdesign/core/Selector';
import { Markdown } from '@astryxdesign/core/Markdown';
import { Spinner } from '@astryxdesign/core/Spinner';
import { api, errorMessage, type SkillFileContent, type SkillView } from '../api';
import { formatBytes } from '../format';
import { ErrorBanner } from './ErrorBanner';

export type ReaderTarget = { source: string; name: string; description: string };

// stripFrontMatter drops the YAML header so the rendered SKILL.md starts with
// its body; the description is shown separately.
export function stripFrontMatter(text: string): string {
  if (!text.startsWith('---')) return text;
  const end = text.indexOf('\n---', 3);
  if (end < 0) return text;
  const after = text.indexOf('\n', end + 4);
  return after < 0 ? '' : text.slice(after + 1);
}

export function SkillReader({ target, onClose }: { target: ReaderTarget | null; onClose: () => void }) {
  const [files, setFiles] = useState<SkillView['files']>([]);
  const [path, setPath] = useState('SKILL.md');
  const [file, setFile] = useState<SkillFileContent | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    if (!target) return;
    setPath('SKILL.md');
    setFiles([]);
    let live = true;
    api
      .source(target.source)
      .then((s) => {
        if (!live) return;
        const sk = s.skills.find((x) => x.name === target.name);
        setFiles(sk?.files ?? []);
      })
      .catch(() => undefined);
    return () => {
      live = false;
    };
  }, [target]);

  useEffect(() => {
    if (!target) return;
    let live = true;
    setLoading(true);
    setError(null);
    api
      .file(target.source, target.name, path)
      .then((f) => live && setFile(f))
      .catch((e) => live && setError(errorMessage(e)))
      .finally(() => live && setLoading(false));
    return () => {
      live = false;
    };
  }, [target, path]);

  const options = files.length > 0 ? files.map((f) => f.path) : ['SKILL.md'];
  const isMarkdown = path.toLowerCase().endsWith('.md');

  return (
    <Drawer
      label={target ? `Skill ${target.name}` : 'Skill'}
      isOpen={target !== null}
      onOpenChange={(open) => !open && onClose()}
      side="end"
      width={720}
      padding={4}
    >
      {target && (
        <VStack gap={4}>
          <VStack gap={1}>
            <Heading level={2}>{target.name}</Heading>
            <Text type="supporting" color="secondary">
              From source {target.source}
            </Text>
            <Text type="body">{target.description}</Text>
          </VStack>
          <HStack gap={3} vAlign="end" wrap="wrap">
            <Selector label="File" options={options} value={path} onChange={(v) => setPath(v)} />
            {file && (
              <Text type="supporting" color="secondary">
                {formatBytes(file.size)}
                {file.truncated ? ' · shown in part' : ''}
              </Text>
            )}
          </HStack>
          <ErrorBanner error={error} />
          {loading && <Spinner label="Loading file" />}
          {!loading && file && file.binary && (
            <Text type="body" color="secondary">
              This is a binary file and can’t be shown here.
            </Text>
          )}
          {!loading && file && !file.binary && file.text !== undefined &&
            (isMarkdown ? (
              <Markdown headingLevelStart={3}>{path === 'SKILL.md' ? stripFrontMatter(file.text) : file.text}</Markdown>
            ) : (
              <pre className="file-text">{file.text}</pre>
            ))}
        </VStack>
      )}
    </Drawer>
  );
}
