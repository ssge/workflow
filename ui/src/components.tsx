import { createContext, useContext, useState, type ReactNode } from 'react';
import { Link } from 'react-router';
import type { ErrorObject, Operation } from './api';
import type { CommandState } from './command';

const UTCContext = createContext<{ utc: boolean; setUTC: (value: boolean) => void }>({ utc: false, setUTC: () => {} });

export function UTCProvider({ children }: { children: ReactNode }) {
  const [utc, setUTC] = useState(false);
  return <UTCContext.Provider value={{ utc, setUTC }}>{children}</UTCContext.Provider>;
}

export function UTCToggle() {
  const { utc, setUTC } = useContext(UTCContext);
  return (
    <label className="toggle">
      <input type="checkbox" checked={utc} onChange={event => setUTC(event.target.checked)} /> Show exact UTC
    </label>
  );
}

const localFormat = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium', timeStyle: 'medium' });

// API timestamps are UTC; show them in the viewer's zone unless exact UTC is chosen.
export function Time({ value, empty = '—' }: { value: string | null | undefined; empty?: string }) {
  const { utc } = useContext(UTCContext);
  if (!value) return <>{empty}</>;
  const date = new Date(value);
  const text = utc || Number.isNaN(date.getTime()) ? value : localFormat.format(date);
  return <time dateTime={value} title={value}>{text}</time>;
}

export function ErrorNote({ error, onRetry }: { error: unknown; onRetry?: () => void }) {
  if (!error) return null;
  const text = isErrorObject(error) ? `${error.code}: ${error.message}` : error instanceof Error ? error.message : String(error);
  return (
    <div className="error" role="alert">
      <p>{text}</p>
      {onRetry && <button type="button" onClick={onRetry}>Retry</button>}
    </div>
  );
}

function isErrorObject(value: unknown): value is ErrorObject {
  return typeof value === 'object' && value !== null && 'code' in value && 'message' in value && !(value instanceof Error);
}

type Diagnostic = { file?: string; elementId?: string; field?: string; reason?: string };
type FieldError = { key?: string; reason?: string };

export function ErrorDetails({ error }: { error: ErrorObject }) {
  const diagnostics = Array.isArray(error.details?.diagnostics) ? (error.details!.diagnostics as Diagnostic[]) : [];
  const fields = Array.isArray(error.details?.fields) ? (error.details!.fields as FieldError[]) : [];
  const current = error.details?.currentRevision;
  const byFile = new Map<string, Diagnostic[]>();
  for (const diagnostic of diagnostics) {
    const file = diagnostic.file ?? '(bundle)';
    byFile.set(file, [...(byFile.get(file) ?? []), diagnostic]);
  }
  return (
    <>
      <p className="error-code">{error.code}: {error.message}</p>
      {typeof current === 'number' && <p>Current revision on the server: r{current}</p>}
      {[...byFile].map(([file, items]) => (
        <div key={file}>
          <h4>{file}</h4>
          <ul>
            {items.map((item, index) => (
              <li key={index}>{[item.elementId, item.field].filter(Boolean).join(' · ') || 'model'}: {item.reason}</li>
            ))}
          </ul>
        </div>
      ))}
      {fields.length > 0 && (
        <ul>
          {fields.map((field, index) => <li key={index}>{field.key}: {field.reason}</li>)}
        </ul>
      )}
    </>
  );
}

// Announces a command receipt: never treats acceptance (202) as success.
export function Receipt({ state, success, onResume, onRetry }: {
  state: CommandState;
  success?: (operation: Operation) => ReactNode;
  onResume?: () => void;
  onRetry?: () => void;
}) {
  if (state.phase === 'idle') return null;
  return (
    <div className={`receipt receipt-${state.phase}`} role="status" aria-live="polite">
      {state.phase === 'submitting' && <p>Submitting… <span className="muted">key {state.key}</span></p>}
      {state.phase === 'pending' && (
        <>
          <p><strong>Operation {state.operationId}</strong> · Pending</p>
          <p className="muted">Accepted; waiting for the result. It is safe to leave and <Link to={`/receipts?operationId=${encodeURIComponent(state.operationId)}`}>check this receipt later</Link>.</p>
        </>
      )}
      {state.phase === 'succeeded' && (
        <>
          <p><strong>Operation {state.operation.operationId}</strong> · SUCCEEDED</p>
          {success?.(state.operation)}
        </>
      )}
      {state.phase === 'failed' && state.operation.error && (
        <>
          <p><strong>Operation {state.operation.operationId}</strong> · FAILED</p>
          <ErrorDetails error={state.operation.error} />
        </>
      )}
      {state.phase === 'rejected' && (
        <>
          <p><strong>Not accepted</strong> (HTTP {state.status})</p>
          <ErrorDetails error={state.error} />
        </>
      )}
      {state.phase === 'unconfirmed' && (
        <>
          <p><strong>Outcome not confirmed</strong>{state.operationId ? ` for operation ${state.operationId}` : ''}.</p>
          <p className="muted">{state.message}. Idempotency key: <code>{state.key}</code></p>
          {state.operationId && onResume && <button type="button" onClick={onResume}>Resume lookup</button>}
          {!state.operationId && onRetry && <button type="button" onClick={onRetry}>Retry with the same key</button>}
        </>
      )}
    </div>
  );
}

export function StatusBadge({ status }: { status: string }) {
  return <span className={`badge badge-${status.toLowerCase()}`}>{status}</span>;
}
