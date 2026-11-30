import { useState, type FormEvent } from 'react';
import { Link, useSearchParams } from 'react-router';
import { keepPreviousData, useQuery } from '@tanstack/react-query';
import { listInstances, type InstanceFilter } from '@/lib/api';
import { Time, ZoneHint } from '@/lib/time';
import { ErrorNote, Heading, Hint, Ident, Loading, Pager, Screen, stackedTable, StatusBadge } from '@/components/app/common';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select';
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table';

const names = ['processKey', 'version', 'status'] as const;
type Filter = Record<typeof names[number], string>;

function toParams(filter: Filter) {
  const query = new URLSearchParams();
  for (const name of names) {
    const value = filter[name].trim();
    if (value) query.set(name, value);
  }
  return query;
}

// Screen 09. Filters live in the URL so that returning from an instance keeps them.
export function InstancesPage() {
  const [params, setParams] = useSearchParams();
  const applied = Object.fromEntries(names.map(name => [name, params.get(name) ?? ''])) as Filter;
  const [draft, setDraft] = useState(applied);
  const [nonce, setNonce] = useState(0);

  const apply = (event: FormEvent) => {
    event.preventDefault();
    const next = toParams(draft);
    // Re-applying unchanged filters is an explicit refresh from page one.
    if (next.toString() === params.toString()) setNonce(value => value + 1);
    else setParams(next);
  };

  return (
    <Screen crumbs={[{ label: 'Workflow', to: '/' }, { label: 'Instances' }]} role="Operator">
      <Heading>Instances</Heading>
      <form onSubmit={apply} className="flex flex-wrap items-end gap-3 rounded-md border bg-muted/50 p-3">
        <div className="grid gap-1.5">
          <Label htmlFor="filter-key">Process key</Label>
          <Input id="filter-key" className="w-56" value={draft.processKey} placeholder="Any" autoComplete="off" spellCheck={false}
            onChange={event => setDraft({ ...draft, processKey: event.target.value })} />
        </div>
        <div className="grid gap-1.5">
          <Label htmlFor="filter-version">Version</Label>
          <Input id="filter-version" className="w-24" inputMode="numeric" value={draft.version} placeholder="Any" autoComplete="off"
            onChange={event => setDraft({ ...draft, version: event.target.value })} />
        </div>
        <div className="grid gap-1.5">
          <Label htmlFor="filter-status">Status</Label>
          <NativeSelect id="filter-status" value={draft.status} onChange={event => setDraft({ ...draft, status: event.target.value })}>
            <NativeSelectOption value="">Any</NativeSelectOption>
            <NativeSelectOption value="RUNNING">RUNNING</NativeSelectOption>
            <NativeSelectOption value="INCIDENT">INCIDENT</NativeSelectOption>
            <NativeSelectOption value="COMPLETED">COMPLETED</NativeSelectOption>
          </NativeSelect>
        </div>
        <Button type="submit">Apply</Button>
      </form>
      <ZoneHint exactToggle />
      <Results key={`${params.toString()}#${nonce}`} filter={applied} from={params.toString()} />
      <Hint>RUNNING includes parked waits. Exact matches only; no totals.</Hint>
    </Screen>
  );
}

function Results({ filter, from }: { filter: Filter; from: string }) {
  const [cursors, setCursors] = useState<string[]>([]);
  const query: InstanceFilter = { ...filter, cursor: cursors[cursors.length - 1] };
  const instances = useQuery({
    queryKey: ['instances', query],
    queryFn: ({ signal }) => listInstances(query, signal),
    placeholderData: keepPreviousData,
    staleTime: 0,
  });
  const items = instances.data?.items ?? [];
  return (
    <div className="space-y-3">
      <ErrorNote error={instances.error} stale={Boolean(instances.data)} onRetry={() => void instances.refetch()} />
      {instances.isPending && <Loading />}
      {instances.data && items.length === 0 && (
        <div className="rounded-md border border-dashed p-6 text-center text-sm">No instances match these filters.</div>
      )}
      {items.length > 0 && (
        <Table className={stackedTable} aria-busy={instances.isFetching}>
          <TableHeader>
            <TableRow>
              <TableHead>Instance</TableHead>
              <TableHead>Pin</TableHead>
              <TableHead>Status</TableHead>
              <TableHead>Revision</TableHead>
              <TableHead>Started</TableHead>
              <TableHead>Completed</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {items.map(instance => (
              <TableRow key={instance.instanceId}>
                <TableCell data-label="Instance">
                  <Link className="font-semibold text-primary underline" to={`/instances/${encodeURIComponent(instance.instanceId)}`} state={{ from }}>
                    <Ident value={instance.instanceId} className="max-w-[32ch]" /><span aria-hidden="true"> →</span>
                  </Link>
                </TableCell>
                <TableCell data-label="Pin">v{instance.version} <span className="text-xs text-muted-foreground">{instance.processKey}</span></TableCell>
                <TableCell data-label="Status"><StatusBadge status={instance.status} /></TableCell>
                <TableCell data-label="Revision">r{instance.revision}</TableCell>
                <TableCell data-label="Started"><Time value={instance.createdAt} withSeconds /></TableCell>
                <TableCell data-label="Completed"><Time value={instance.endedAt} withSeconds /></TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      )}
      {instances.data && (
        <Pager hasPrevious={cursors.length > 0} next={instances.data.nextCursor}
          onFirst={() => setCursors([])} onNext={next => setCursors(current => [...current, next])} />
      )}
    </div>
  );
}
