import { useState, type FormEvent } from 'react';
import { Link, useSearchParams } from 'react-router';
import { useQuery } from '@tanstack/react-query';
import { Search } from 'lucide-react';
import { ApiError, getJSON, operationByKeyPath, operationPath, type Operation } from '@/lib/api';
import { ErrorDetails, ErrorNote, Heading, Hint, Loading, Note, Screen, StatusBadge } from '@/components/app/common';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select';

type By = 'operationId' | 'key';
type Lookup = { by: By; value: string; startedAt: number };

const pollTimeoutMs = 120_000;

// Screen 17: recovers a receipt by operation ID or by the producer's
// idempotency key (encoded as one path segment). There is no receipt list.
export function ReceiptsPage() {
  const [params, setParams] = useSearchParams();
  const initialBy: By = params.has('key') ? 'key' : 'operationId';
  const [by, setBy] = useState<By>(initialBy);
  const [value, setValue] = useState(params.get(initialBy) ?? '');
  const [lookup, setLookup] = useState<Lookup | null>(() => {
    const initial = params.get(initialBy);
    return initial ? { by: initialBy, value: initial, startedAt: Date.now() } : null;
  });

  const find = (event: FormEvent) => {
    event.preventDefault();
    const text = value.trim();
    if (!text) return;
    setParams({ [by]: text }, { replace: true });
    setLookup({ by, value: text, startedAt: Date.now() });
  };

  return (
    <Screen crumbs={[{ label: 'Workflow', to: '/' }, { label: 'Receipts' }]} role="Operator">
      <Heading>Check a command</Heading>
      <form className="flex flex-wrap items-end gap-3" onSubmit={find}>
        <div className="grid gap-1.5">
          <Label htmlFor="receipt-by">Look up by</Label>
          <NativeSelect id="receipt-by" value={by} onChange={event => setBy(event.target.value as By)}>
            <NativeSelectOption value="operationId">Operation ID</NativeSelectOption>
            <NativeSelectOption value="key">Idempotency key</NativeSelectOption>
          </NativeSelect>
        </div>
        <div className="grid min-w-64 flex-1 gap-1.5">
          <Label htmlFor="receipt-value">ID or producer key</Label>
          <Input id="receipt-value" className="font-mono" value={value} onChange={event => setValue(event.target.value)} autoComplete="off" spellCheck={false} />
        </div>
        <Button type="submit" disabled={!value.trim()}><Search aria-hidden="true" />Find</Button>
      </form>
      {lookup && <ReceiptLookup key={`${lookup.by}:${lookup.value}:${lookup.startedAt}`} lookup={lookup}
        onResume={() => setLookup({ ...lookup, startedAt: Date.now() })} />}
    </Screen>
  );
}

function ReceiptLookup({ lookup, onResume }: { lookup: Lookup; onResume: () => void }) {
  const receipt = useQuery({
    queryKey: ['receipt', lookup.by, lookup.value, lookup.startedAt],
    queryFn: ({ signal }) => getJSON<Operation>(lookup.by === 'key' ? operationByKeyPath(lookup.value) : operationPath(lookup.value), signal),
    gcTime: 0,
    refetchInterval: query => {
      if (query.state.data?.status !== 'PENDING' || Date.now() - lookup.startedAt > pollTimeoutMs) return false;
      return Math.min(200 * 2 ** query.state.dataUpdateCount, 2000);
    },
  });
  const operation = receipt.data;

  if (receipt.isPending) return <Loading label="Looking up…" />;
  if (receipt.error instanceof ApiError && receipt.error.status === 404) {
    return <Note role="status">No receipt found for {lookup.by === 'key' ? 'idempotency key' : 'operation'} <code>{lookup.value}</code>.</Note>;
  }
  if (!operation) return <ErrorNote error={receipt.error} onRetry={onResume} />;

  const result = operation.result as { instanceId?: string; processKey?: string; version?: number; revision?: number; taskId?: string } | undefined;
  const polling = operation.status === 'PENDING' && receipt.isFetching;
  const unconfirmed = operation.status === 'PENDING' && (Date.now() - lookup.startedAt > pollTimeoutMs || receipt.isError);
  return (
    <div role="status" aria-live="polite" className="max-w-xl space-y-2 rounded-lg border p-4">
      <p className="flex flex-wrap items-center gap-2"><code className="font-semibold">{operation.operationId}</code> · <StatusBadge status={operation.status} /></p>
      {operation.status === 'PENDING' && (
        <>
          <Hint>Accepted; waiting for a result. It is safe to leave and check this ID later.{polling && ' Checking…'}</Hint>
          {unconfirmed && (
            <Note tone="warn">Outcome not confirmed. <Button type="button" variant="link" className="h-auto p-0" onClick={onResume}>Resume lookup</Button></Note>
          )}
        </>
      )}
      {operation.status === 'SUCCEEDED' && result && (
        <ul className="list-inside list-disc text-sm">
          {result.taskId && <li>Task <Link className="underline" to={`/tasks/${encodeURIComponent(result.taskId)}`}>{result.taskId}</Link></li>}
          {result.instanceId && <li>Instance <Link className="underline" to={`/instances/${encodeURIComponent(result.instanceId)}`}>{result.instanceId}</Link></li>}
          {result.processKey && (
            <li>Process <Link className="underline" to={`/definitions/${encodeURIComponent(result.processKey)}`}>{result.processKey}</Link>{result.version !== undefined && ` v${result.version}`}</li>
          )}
          {result.revision !== undefined && <li>Committed r{result.revision}</li>}
        </ul>
      )}
      {operation.status === 'FAILED' && operation.error && <ErrorDetails error={operation.error} />}
    </div>
  );
}
