import { useEffect, useState, type FormEvent } from 'react';
import { Link, useSearchParams } from 'react-router';
import { ApiError, getJSON, operationByKeyPath, operationPath, waitForOperation, type Operation } from '../api';
import { ErrorDetails, ErrorNote } from '../components';

type By = 'operationId' | 'key';
type Lookup = { by: By; value: string; nonce: number };
type Outcome =
  | { kind: 'loading' }
  | { kind: 'found'; operation: Operation; polling: boolean }
  | { kind: 'missing' }
  | { kind: 'error'; error: unknown };

// Recovers a receipt by operation ID or by the producer's idempotency key.
export function ReceiptsPage() {
  const [params, setParams] = useSearchParams();
  const initialBy: By = params.has('key') ? 'key' : 'operationId';
  const [by, setBy] = useState<By>(initialBy);
  const [value, setValue] = useState(params.get(initialBy) ?? '');
  const [lookup, setLookup] = useState<Lookup | null>(() => {
    const initial = params.get(initialBy);
    return initial ? { by: initialBy, value: initial, nonce: 0 } : null;
  });
  const [outcome, setOutcome] = useState<Outcome>();

  useEffect(() => {
    if (!lookup) return;
    const abort = new AbortController();
    setOutcome({ kind: 'loading' });
    (async () => {
      try {
        const path = lookup.by === 'key' ? operationByKeyPath(lookup.value) : operationPath(lookup.value);
        const operation = await getJSON<Operation>(path, abort.signal);
        if (operation.status !== 'PENDING') {
          setOutcome({ kind: 'found', operation, polling: false });
          return;
        }
        setOutcome({ kind: 'found', operation, polling: true });
        const terminal = await waitForOperation(operation.operationId, abort.signal);
        setOutcome({ kind: 'found', operation: terminal, polling: false });
      } catch (error) {
        if (abort.signal.aborted) return;
        if (error instanceof ApiError && error.status === 404) setOutcome({ kind: 'missing' });
        else setOutcome(current => (current?.kind === 'found' ? { ...current, polling: false } : { kind: 'error', error }));
      }
    })();
    return () => abort.abort();
  }, [lookup]);

  const find = (event: FormEvent) => {
    event.preventDefault();
    const text = value.trim();
    if (!text) return;
    setParams({ [by]: text });
    setLookup(current => ({ by, value: text, nonce: (current?.nonce ?? 0) + 1 }));
  };

  return (
    <section>
      <h1>Check a command</h1>
      <form className="filters" onSubmit={find}>
        <div className="field">
          <label htmlFor="receipt-by">Look up by</label>
          <select id="receipt-by" value={by} onChange={event => setBy(event.target.value as By)}>
            <option value="operationId">Operation ID</option>
            <option value="key">Idempotency key</option>
          </select>
        </div>
        <div className="field">
          <label htmlFor="receipt-value">ID or producer key</label>
          <input id="receipt-value" value={value} onChange={event => setValue(event.target.value)} autoComplete="off" spellCheck={false} />
        </div>
        <button type="submit" disabled={!value.trim()}>Find</button>
      </form>
      {outcome?.kind === 'loading' && <p className="muted" aria-live="polite">Looking up…</p>}
      {outcome?.kind === 'missing' && <p role="status">No receipt found for {lookup?.by === 'key' ? 'idempotency key' : 'operation'} {lookup?.value}.</p>}
      {outcome?.kind === 'error' && <ErrorNote error={outcome.error} onRetry={() => setLookup(current => current && { ...current, nonce: current.nonce + 1 })} />}
      {outcome?.kind === 'found' && <ReceiptCard operation={outcome.operation} polling={outcome.polling} onResume={() => setLookup(current => current && { ...current, nonce: current.nonce + 1 })} />}
    </section>
  );
}

function ReceiptCard({ operation, polling, onResume }: { operation: Operation; polling: boolean; onResume: () => void }) {
  const result = operation.result as { instanceId?: string; processKey?: string; version?: number; revision?: number; taskId?: string } | undefined;
  return (
    <div className={`card receipt receipt-${operation.status.toLowerCase()}`} role="status" aria-live="polite">
      <p><strong>{operation.operationId}</strong> · {operation.status}</p>
      {operation.status === 'PENDING' && (
        <>
          <p className="muted">Accepted; waiting for a result. It is safe to leave and check this ID later.</p>
          {!polling && <button type="button" onClick={onResume}>Resume lookup</button>}
        </>
      )}
      {operation.status === 'SUCCEEDED' && result && (
        <ul>
          {result.taskId && <li>Task {result.taskId}</li>}
          {result.instanceId && <li>Instance <Link to={`/instances/${encodeURIComponent(result.instanceId)}`}>{result.instanceId}</Link></li>}
          {result.processKey && <li>Process <Link to={`/definitions?processKey=${encodeURIComponent(result.processKey)}`}>{result.processKey}</Link>{result.version !== undefined && ` v${result.version}`}</li>}
          {result.revision !== undefined && <li>Committed r{result.revision}</li>}
        </ul>
      )}
      {operation.status === 'FAILED' && operation.error && <ErrorDetails error={operation.error} />}
    </div>
  );
}
