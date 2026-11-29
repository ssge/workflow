import { useRef, useState, type ChangeEvent } from 'react';
import { Link } from 'react-router';
import { useQueryClient } from '@tanstack/react-query';
import { Plus, Trash2, Upload } from 'lucide-react';
import { apiPath } from '@/lib/api';
import { useCommand } from '@/lib/command';
import { Heading, Hint, Note, Receipt, Screen, stackedTable, Toolbar } from '@/components/app/common';
import { Button } from '@/components/ui/button';
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table';
import { bpmnPath, versionsPath } from './DefinitionsPage';

type BundleFile = { name: string; content: string };

function kind(name: string) {
  const extension = name.split('.').pop()?.toLowerCase();
  return extension === 'bpmn' ? 'BPMN process' : extension === 'dmn' ? 'DMN decision' : extension === 'form' ? 'Form' : 'Resource';
}

async function read(list: FileList | null): Promise<BundleFile[]> {
  return Promise.all([...(list ?? [])].map(async file => ({ name: file.name, content: await file.text() })));
}

// Screen 07: the whole bundle is sent in one Deploy command; nothing is
// uploaded before "Publish version".
export function DeployPage() {
  const queryClient = useQueryClient();
  const [files, setFiles] = useState<BundleFile[]>([]);
  const [problem, setProblem] = useState<string>();
  const addInput = useRef<HTMLInputElement>(null);
  const replaceInput = useRef<HTMLInputElement>(null);
  const replaceIndex = useRef<number | null>(null);
  const command = useCommand('deploy', async operation => {
    if (operation.status === 'SUCCEEDED') await queryClient.invalidateQueries({ queryKey: ['definitions'] });
  });

  const add = async (event: ChangeEvent<HTMLInputElement>) => {
    const input = event.target;
    try {
      const added = await read(input.files);
      setFiles(current => {
        const next = [...current];
        for (const file of added) {
          const existing = next.findIndex(item => item.name === file.name);
          if (existing >= 0) next[existing] = file; else next.push(file);
        }
        return next;
      });
      setProblem(undefined);
    } catch (error) {
      setProblem(`Could not read the file: ${error instanceof Error ? error.message : String(error)}`);
    } finally {
      input.value = '';
    }
  };
  const replace = async (event: ChangeEvent<HTMLInputElement>) => {
    const input = event.target;
    const index = replaceIndex.current;
    try {
      const [file] = await read(input.files);
      if (file && index !== null) setFiles(current => current.map((item, position) => (position === index ? file : item)));
    } catch (error) {
      setProblem(`Could not read the file: ${error instanceof Error ? error.message : String(error)}`);
    } finally {
      input.value = '';
      replaceIndex.current = null;
    }
  };
  const publish = () => {
    if (files.length > 0) void command.submit(apiPath('deployments'), JSON.stringify({ files }));
  };

  return (
    <Screen crumbs={[{ label: 'Definitions', to: '/definitions' }, { label: 'Deploy' }]} role="Operator">
      <div>
        <Heading>Publish a new version</Heading>
        <Hint>Choose one BPMN file and its resources (forms, decisions). Click a filename to replace it.</Hint>
      </div>
      <input ref={addInput} id="bundle-files" type="file" multiple className="sr-only" tabIndex={-1} aria-label="Bundle files"
        accept=".bpmn,.dmn,.form,.xml,.json" onChange={event => void add(event)} disabled={command.busy} />
      <input ref={replaceInput} type="file" className="sr-only" tabIndex={-1} aria-hidden="true" onChange={event => void replace(event)} />
      <Button type="button" variant="outline" onClick={() => addInput.current?.click()} disabled={command.busy}>
        <Plus aria-hidden="true" />Add file
      </Button>
      {problem && <Note tone="error" role="alert">{problem}</Note>}
      {files.length === 0 ? (
        <div className="rounded-md border border-dashed p-6 text-center text-sm text-muted-foreground">No files selected.</div>
      ) : (
        <Table className={stackedTable}>
          <TableHeader>
            <TableRow><TableHead>Selected file</TableHead><TableHead>Type</TableHead><TableHead>Remove</TableHead></TableRow>
          </TableHeader>
          <TableBody>
            {files.map((file, index) => (
              <TableRow key={file.name}>
                <TableCell data-label="Selected file">
                  <button type="button" className="font-medium text-primary underline underline-offset-3" disabled={command.busy}
                    title="Replace this file" aria-label={`${file.name} (replace)`}
                    onClick={() => { replaceIndex.current = index; replaceInput.current?.click(); }}>
                    {file.name}
                  </button>
                </TableCell>
                <TableCell data-label="Type">{kind(file.name)} <span className="text-xs text-muted-foreground">· {new Blob([file.content]).size.toLocaleString()} bytes</span></TableCell>
                <TableCell data-label="Remove">
                  <Button type="button" variant="ghost" size="icon-sm" aria-label={`Remove ${file.name}`} disabled={command.busy}
                    onClick={() => setFiles(current => current.filter((_, position) => position !== index))}>
                    <Trash2 aria-hidden="true" />
                  </Button>
                </TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      )}
      <Toolbar>
        <Button type="button" onClick={publish} disabled={files.length === 0 || command.busy}><Upload aria-hidden="true" />Publish version</Button>
        <Hint>A new publish creates a version even if the content is unchanged. It never migrates existing instances.</Hint>
      </Toolbar>
      <Receipt state={command.state} onResume={command.resume} onRetry={command.retry} success={operation => {
        const result = operation.result as { processKey?: string; version?: number } | undefined;
        return result?.processKey && result.version !== undefined ? (
          <p>
            Published <Link className="underline" to={versionsPath(result.processKey)}>{result.processKey} v{result.version}</Link>
            {' · '}<Link className="underline" to={bpmnPath(result.processKey, result.version)}>view BPMN</Link>
          </p>
        ) : null;
      }} />
    </Screen>
  );
}
