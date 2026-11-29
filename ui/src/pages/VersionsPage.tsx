import { useState, type FormEvent } from 'react';
import { Link, useNavigate, useParams } from 'react-router';
import { useQuery } from '@tanstack/react-query';
import { Eye, Play } from 'lucide-react';
import { apiPath, getJSON, objectText, withQuery, type DefinitionVersion, type Page } from '@/lib/api';
import { useCommand } from '@/lib/command';
import { Time, ZoneHint } from '@/lib/time';
import { ErrorNote, Heading, Hint, Loading, Note, Receipt, Screen, stackedTable, StatusBadge } from '@/components/app/common';
import { Button } from '@/components/ui/button';
import { Label } from '@/components/ui/label';
import { Textarea } from '@/components/ui/textarea';
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle, DialogTrigger } from '@/components/ui/dialog';
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table';
import { bpmnPath } from './DefinitionsPage';

// Every page is read so that the current head is known even when it is not
// on the first page; the list stays in ascending version order.
export async function allVersions(processKey: string, signal?: AbortSignal) {
  const items: DefinitionVersion[] = [];
  let cursor: string | undefined;
  do {
    const page: Page<DefinitionVersion> = await getJSON(withQuery(apiPath('definitions', processKey, 'versions'), { limit: '200', cursor }), signal);
    items.push(...page.items);
    cursor = page.nextCursor ?? undefined;
  } while (cursor);
  return items;
}

export function useVersions(processKey: string) {
  return useQuery({ queryKey: ['versions', processKey], queryFn: ({ signal }) => allVersions(processKey, signal) });
}

// Screen 05 with the start dialog (08) over it.
export function VersionsPage() {
  const { processKey = '' } = useParams();
  const versions = useVersions(processKey);
  const head = versions.data?.find(version => version.label === 'CURRENT');

  return (
    <Screen crumbs={[{ label: 'Definitions', to: '/definitions' }, { label: processKey }]} role="Operator">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <Heading>{processKey}</Heading>
        {head && <StartInstance processKey={processKey} head={head.version} />}
      </div>
      <ZoneHint exactToggle />
      <ErrorNote error={versions.error} stale={Boolean(versions.data)} onRetry={() => void versions.refetch()} />
      {versions.isPending && <Loading />}
      {versions.data && versions.data.length === 0 && <Note>No versions are published for this key.</Note>}
      {versions.data && versions.data.length > 0 && (
        <>
          <Table className={stackedTable}>
            <TableHeader>
              <TableRow>
                <TableHead>Version</TableHead>
                <TableHead>Lifecycle</TableHead>
                <TableHead>Running instances</TableHead>
                <TableHead>Published</TableHead>
                <TableHead>BPMN</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {versions.data.map(version => (
                <TableRow key={version.version}>
                  <TableCell data-label="Version" className="font-semibold">v{version.version}</TableCell>
                  <TableCell data-label="Lifecycle"><StatusBadge status={version.label} /></TableCell>
                  <TableCell data-label="Running instances">
                    {typeof version.runningInstanceCount === 'number' ? (
                      <Link
                        className="text-primary underline"
                        to={`/instances?processKey=${encodeURIComponent(processKey)}&version=${version.version}&status=RUNNING`}
                        title={`Running instances of v${version.version}`}
                      >
                        {version.runningInstanceCount}
                      </Link>
                    ) : '—'}
                  </TableCell>
                  <TableCell data-label="Published"><Time value={version.createdAt} /></TableCell>
                  <TableCell data-label="BPMN">
                    <Button asChild variant="ghost" size="icon-sm">
                      <Link to={bpmnPath(processKey, version.version)} aria-label={`View BPMN for ${processKey} v${version.version}`} title={`View BPMN of v${version.version}`}>
                        <Eye aria-hidden="true" />
                      </Link>
                    </Button>
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
          <Hint>End of versions · ascending version. Running instances counts RUNNING instances pinned to that version; incidents are not running.</Hint>
        </>
      )}
    </Screen>
  );
}

function StartInstance({ processKey, head }: { processKey: string; head: number }) {
  const navigate = useNavigate();
  const [open, setOpen] = useState(false);
  const [variables, setVariables] = useState('');
  const [problem, setProblem] = useState<string>();
  const command = useCommand('start', operation => {
    const result = operation.result as { instanceId?: string } | undefined;
    if (operation.status === 'SUCCEEDED' && result?.instanceId) navigate(`/instances/${encodeURIComponent(result.instanceId)}`);
  });

  const change = (next: boolean) => {
    if (command.busy) return;
    if (next) {
      command.reset();
      setProblem(undefined);
    }
    setOpen(next);
  };
  const submit = (event: FormEvent) => {
    event.preventDefault();
    let text: string | undefined;
    try {
      text = objectText(variables, 'Initial variables');
    } catch (error) {
      setProblem(error instanceof Error ? error.message : String(error));
      return;
    }
    setProblem(undefined);
    const body = text === undefined
      ? JSON.stringify({ processKey })
      : `{"processKey":${JSON.stringify(processKey)},"variables":${text}}`;
    void command.submit(apiPath('instances'), body);
  };

  return (
    <div className="flex flex-col items-end gap-1">
      <Dialog open={open} onOpenChange={change}>
        <DialogTrigger asChild>
          <Button type="button"><Play aria-hidden="true" />Start instance</Button>
        </DialogTrigger>
        <DialogContent className="sm:max-w-lg" showCloseButton={!command.busy}>
          <form onSubmit={submit} className="grid gap-4">
            <DialogHeader>
              <DialogTitle>Start instance</DialogTitle>
              <DialogDescription>
                Starts <strong>{processKey}</strong>. Last observed head: v{head}. The instance will use the current head when it is created.
              </DialogDescription>
            </DialogHeader>
            <div className="grid gap-1.5">
              <Label htmlFor="start-variables">Initial variables</Label>
              <Textarea id="start-variables" className="font-mono" rows={5} value={variables} placeholder='{"amount": 6}' spellCheck={false}
                aria-describedby="start-variables-help" aria-invalid={Boolean(problem)} disabled={command.busy} onChange={event => setVariables(event.target.value)} />
              <Hint id="start-variables-help">JSON object (optional). Leave blank to start without variables.</Hint>
              {problem && <p className="text-sm text-destructive" role="alert">{problem}</p>}
            </div>
            <Receipt state={command.state} onResume={command.resume} onRetry={command.retry} success={operation => {
              const result = operation.result as { instanceId?: string; version?: number } | undefined;
              return result?.instanceId
                ? <p>Created <Link className="underline" to={`/instances/${encodeURIComponent(result.instanceId)}`}>{result.instanceId}</Link> on v{result.version}.</p>
                : null;
            }} />
            <DialogFooter>
              <Button type="button" variant="outline" onClick={() => change(false)} disabled={command.busy}>{command.state.phase === 'idle' ? 'Cancel' : 'Close'}</Button>
              <Button type="submit" disabled={command.busy}>Start instance</Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>
      <Hint className="text-xs">on current head v{head}</Hint>
    </div>
  );
}
