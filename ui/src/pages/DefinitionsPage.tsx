import { useState, type FormEvent } from 'react';
import { Link, useNavigate } from 'react-router';
import { keepPreviousData, useQuery } from '@tanstack/react-query';
import { ArrowRight, Plus, RefreshCw } from 'lucide-react';
import { listDefinitions } from '@/lib/api';
import { Time, ZoneHint } from '@/lib/time';
import { ErrorNote, Heading, Hint, Loading, Pager, Screen, stackedTable, Toolbar } from '@/components/app/common';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table';

export function versionsPath(processKey: string) {
  return `/definitions/${encodeURIComponent(processKey)}`;
}

export function bpmnPath(processKey: string, version: number) {
  return `/definitions/${encodeURIComponent(processKey)}/versions/${version}/bpmn`;
}

// Screen 04: one row per published process key, with its current head.
export function DefinitionsPage() {
  const [cursors, setCursors] = useState<string[]>([]);
  const cursor = cursors[cursors.length - 1];
  const definitions = useQuery({
    queryKey: ['definitions', cursor],
    queryFn: ({ signal }) => listDefinitions(cursor, signal),
    placeholderData: keepPreviousData,
  });
  const items = definitions.data?.items ?? [];

  return (
    <Screen crumbs={[{ label: 'Workflow', to: '/' }, { label: 'Definitions' }]} role="Operator">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <Heading>Definitions</Heading>
        <Toolbar>
          <Button asChild><Link to="/definitions/deploy"><Plus aria-hidden="true" />Deploy bundle</Link></Button>
          <Button type="button" variant="outline" onClick={() => (cursors.length ? setCursors([]) : void definitions.refetch())} disabled={definitions.isFetching}>
            <RefreshCw aria-hidden="true" />Refresh
          </Button>
        </Toolbar>
      </div>
      <ZoneHint exactToggle />
      <ErrorNote error={definitions.error} stale={Boolean(definitions.data)} onRetry={() => void definitions.refetch()} />
      {definitions.isPending && <Loading />}
      {definitions.data && items.length === 0 && !cursor && (
        <div className="rounded-md border border-dashed p-6 text-center">
          <p className="font-medium">No definitions deployed.</p>
          <Button asChild variant="link"><Link to="/definitions/deploy">Deploy a bundle</Link></Button>
        </div>
      )}
      {items.length > 0 && (
        <Table className={stackedTable} aria-busy={definitions.isFetching}>
          <TableHeader>
            <TableRow>
              <TableHead>Process key</TableHead>
              <TableHead>Current version</TableHead>
              <TableHead>Published</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {items.map(definition => (
              <TableRow key={definition.processKey}>
                <TableCell data-label="Process key">
                  <div className="flex flex-col">
                    <Link className="font-semibold text-primary underline" to={versionsPath(definition.processKey)}>
                      {definition.processKey}<span aria-hidden="true"> →</span>
                    </Link>
                    {definition.processName && <span className="text-xs text-muted-foreground">{definition.processName}</span>}
                  </div>
                </TableCell>
                <TableCell data-label="Current version">v{definition.currentVersion}</TableCell>
                <TableCell data-label="Published"><Time value={definition.publishedAt} /></TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      )}
      {definitions.data && (
        <Pager
          hasPrevious={cursors.length > 0}
          next={definitions.data.nextCursor}
          onFirst={() => setCursors([])}
          onNext={next => setCursors(current => [...current, next])}
          end="End of definitions · ascending process key"
        />
      )}
      <FindVersions />
    </Screen>
  );
}

function FindVersions() {
  const navigate = useNavigate();
  const [processKey, setProcessKey] = useState('');
  const find = (event: FormEvent) => {
    event.preventDefault();
    const key = processKey.trim();
    if (key) navigate(versionsPath(key));
  };
  return (
    <form onSubmit={find} className="flex flex-wrap items-end gap-2 border-t pt-4" aria-labelledby="find-versions">
      <p id="find-versions" className="w-full text-sm font-semibold">Open a definition by key</p>
      <div className="grid gap-1.5">
        <Label htmlFor="definition-key">Process key</Label>
        <Input id="definition-key" className="w-64" value={processKey} autoComplete="off" spellCheck={false} onChange={event => setProcessKey(event.target.value)} />
      </div>
      <Button type="submit" variant="outline" disabled={!processKey.trim()}>Find versions<ArrowRight aria-hidden="true" /></Button>
      <Hint className="w-full">Exact process key; opens its version history.</Hint>
    </form>
  );
}
