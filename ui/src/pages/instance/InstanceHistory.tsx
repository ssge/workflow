import { useEffect, useState } from 'react';
import { keepPreviousData, useQuery } from '@tanstack/react-query';
import { RefreshCw } from 'lucide-react';
import { listHistory } from '@/lib/api';
import { Time } from '@/lib/time';
import { ErrorNote, Hint, Loading, Pager, stackedTable, Toolbar } from '@/components/app/common';
import { Button } from '@/components/ui/button';
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table';
import { useInstanceContext } from './InstanceLayout';

// Screen 11: committed journal rows in revision order.
export function InstanceHistory() {
  const { instanceId } = useInstanceContext();
  const [cursors, setCursors] = useState<string[]>([]);
  const cursor = cursors[cursors.length - 1];
  const history = useQuery({
    queryKey: ['history', instanceId, cursor],
    queryFn: ({ signal }) => listHistory(instanceId, cursor, signal),
    placeholderData: keepPreviousData,
  });
  const { refetch } = history;
  useEffect(() => {
    void refetch();
  }, [refetch]);
  const items = history.data?.items ?? [];

  return (
    <div className="space-y-3">
      <ErrorNote error={history.error} stale={Boolean(history.data)} onRetry={() => void refetch()} />
      {history.isPending && <Loading />}
      {history.data && items.length === 0 && <Hint>No committed transitions on this page.</Hint>}
      {items.length > 0 && (
        <Table className={stackedTable} aria-busy={history.isFetching}>
          <TableHeader>
            <TableRow><TableHead>Rev</TableHead><TableHead>Time</TableHead><TableHead>Kind</TableHead><TableHead>Element</TableHead></TableRow>
          </TableHeader>
          <TableBody>
            {items.map(entry => (
              <TableRow key={entry.revision}>
                <TableCell data-label="Rev">r{entry.revision}</TableCell>
                <TableCell data-label="Time"><Time value={entry.at} withSeconds /></TableCell>
                <TableCell data-label="Kind" className="font-mono text-xs">{entry.kind}</TableCell>
                <TableCell data-label="Element">
                  {entry.elementId ? <code>{entry.elementId}</code> : <span className="text-muted-foreground">—</span>}
                  {entry.fromVersion !== undefined && entry.toVersion !== undefined && (
                    <span className="ml-2 text-xs text-muted-foreground">v{entry.fromVersion} → v{entry.toVersion}</span>
                  )}
                </TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      )}
      {history.data && (
        <Pager hasPrevious={cursors.length > 0} next={history.data.nextCursor} end="Ascending revision · end of currently read history"
          onFirst={() => setCursors([])} onNext={next => setCursors(current => [...current, next])} />
      )}
      <Toolbar>
        <Button type="button" variant="outline" onClick={() => void refetch()} disabled={history.isFetching}><RefreshCw aria-hidden="true" />Refresh</Button>
      </Toolbar>
    </div>
  );
}
