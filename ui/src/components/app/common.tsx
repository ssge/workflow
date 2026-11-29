import { useEffect, useState, type ReactNode } from 'react';
import { Link } from 'react-router';
import { cn } from '@/lib/utils';
import { Button } from '@/components/ui/button';
import { Badge } from '@/components/ui/badge';
import { errorText, type ErrorObject, type Operation } from '@/lib/api';
import type { CommandState } from '@/lib/command';

export type Crumb = { label: string; to?: string };

// A screen as drawn in the wireframes: a framed panel whose top bar carries
// the breadcrumb and the journey it belongs to.
export function Screen({ crumbs, role, children, className }: {
  crumbs: Crumb[];
  role: string;
  children: ReactNode;
  className?: string;
}) {
  return (
    <section className={cn('overflow-hidden rounded-lg border-[1.5px] border-[#768e90] bg-card', className)}>
      <div className="flex flex-wrap items-center justify-between gap-2 border-b border-[#a9bcbd] bg-bar px-3 py-2 text-xs tracking-wide text-bar-foreground sm:px-4">
        <nav aria-label="Breadcrumb">
          <ol className="flex flex-wrap items-center gap-1">
            {crumbs.map((crumb, index) => (
              <li key={index} className="flex min-w-0 items-center gap-1">
                {index > 0 && <span aria-hidden="true">/</span>}
                {crumb.to ? (
                  <Link className="max-w-[28ch] truncate font-semibold text-bar-foreground hover:underline" title={crumb.label} to={crumb.to}>{crumb.label}</Link>
                ) : (
                  <span className="max-w-[28ch] truncate font-semibold" title={crumb.label} aria-current={index === crumbs.length - 1 ? 'page' : undefined}>{crumb.label}</span>
                )}
              </li>
            ))}
          </ol>
        </nav>
        <span>{role}</span>
      </div>
      <div className="space-y-4 p-3 sm:p-5">{children}</div>
    </section>
  );
}

export function Heading({ children, className }: { children: ReactNode; className?: string }) {
  return <h1 className={cn('flex flex-wrap items-center gap-2 text-xl font-semibold tracking-tight [overflow-wrap:anywhere]', className)}>{children}</h1>;
}

export function Hint({ children, className, id }: { children: ReactNode; className?: string; id?: string }) {
  return <p id={id} className={cn('text-sm text-muted-foreground [overflow-wrap:anywhere]', className)}>{children}</p>;
}

export function Note({ children, tone = 'info', className, role }: {
  children: ReactNode;
  tone?: 'info' | 'warn' | 'error' | 'success';
  className?: string;
  role?: string;
}) {
  const tones = {
    info: 'border-l-[#74958b] bg-muted',
    warn: 'border-l-warning-border bg-warning text-warning-foreground',
    error: 'border-l-destructive bg-[#fde8e5] text-[#6e1a12]',
    success: 'border-l-primary bg-[#e0f0e8] text-[#204c3b]',
  };
  return <div role={role} className={cn('rounded-sm border-l-[3px] px-3 py-2 text-sm', tones[tone], className)}>{children}</div>;
}

export function Toolbar({ children, className }: { children: ReactNode; className?: string }) {
  return <div className={cn('flex flex-wrap items-center gap-2', className)}>{children}</div>;
}

const statusTones: Record<string, string> = {
  OPEN: 'bg-accent text-[#29474e]',
  RUNNING: 'bg-accent text-[#29474e]',
  INCIDENT: 'bg-warning text-warning-foreground',
  COMPLETED: 'bg-[#e0f0e8] text-[#204c3b]',
  CANCELLED: 'bg-secondary text-muted-foreground',
  CURRENT: 'bg-[#e0f0e8] text-[#204c3b]',
  DRAINING: 'bg-warning text-warning-foreground',
  DRAINED: 'bg-secondary text-muted-foreground',
};

export function StatusBadge({ status, className }: { status: string; className?: string }) {
  return <Badge className={cn('rounded-sm font-semibold', statusTones[status] ?? 'bg-secondary text-secondary-foreground', className)}>{status}</Badge>;
}

export function ErrorNote({ error, onRetry, stale }: { error: unknown; onRetry?: () => void; stale?: boolean }) {
  if (!error) return null;
  return (
    <Note tone={stale ? 'warn' : 'error'} role="alert" className="flex flex-wrap items-center justify-between gap-2">
      <span>{stale ? 'Showing the last data read; the refresh failed. ' : ''}{errorText(error)}</span>
      {onRetry && <Button type="button" size="sm" variant="outline" onClick={onRetry}>Retry</Button>}
    </Note>
  );
}

type Diagnostic = { file?: string; elementId?: string; field?: string; reason?: string };
type FieldError = { key?: string; reason?: string };

// Error envelope details: model diagnostics grouped by file, then element or
// field and reason; field errors; a conflicting revision.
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
    <div className="space-y-1">
      <p><code className="font-semibold">{error.code}</code>: {error.message}</p>
      {typeof current === 'number' && <p>Current revision on the server: r{current}</p>}
      {[...byFile].map(([file, items]) => (
        <div key={file}>
          <p className="font-semibold">{file}</p>
          <ul className="list-disc pl-5">
            {items.map((item, index) => (
              <li key={index}>{[item.elementId, item.field].filter(Boolean).join(' · ') || 'model'}: {item.reason}</li>
            ))}
          </ul>
        </div>
      ))}
      {fields.length > 0 && (
        <ul className="list-disc pl-5">
          {fields.map((field, index) => <li key={index}>{field.key}: {field.reason}</li>)}
        </ul>
      )}
    </div>
  );
}

export function receiptLink(operationId: string) {
  return `/receipts?operationId=${encodeURIComponent(operationId)}`;
}

// Announces a command receipt politely: acceptance (202) is never success.
export function Receipt({ state, success, failure, onResume, onRetry, pendingLabel = 'Pending' }: {
  state: CommandState;
  success?: (operation: Operation) => ReactNode;
  failure?: (operation: Operation) => ReactNode;
  onResume?: () => void;
  onRetry?: () => void;
  pendingLabel?: string;
}) {
  if (state.phase === 'idle') return null;
  const tone = state.phase === 'succeeded' ? 'success' : state.phase === 'failed' || state.phase === 'rejected' ? 'error'
    : state.phase === 'unconfirmed' ? 'warn' : 'info';
  return (
    <Note tone={tone} role="status" className="space-y-1">
      {state.phase === 'submitting' && <p>Submitting… <span className="text-muted-foreground">key <code>{state.key}</code></span></p>}
      {state.phase === 'pending' && (
        <>
          <p><strong>{state.operationId}</strong> · {pendingLabel}</p>
          <p>Accepted; waiting for the result. It is safe to leave and <Link className="underline" to={receiptLink(state.operationId)}>view the receipt</Link> later.</p>
        </>
      )}
      {state.phase === 'succeeded' && (
        <>
          <p><strong>{state.operation.operationId}</strong> · SUCCEEDED</p>
          {success?.(state.operation)}
        </>
      )}
      {state.phase === 'failed' && (
        <>
          <p><strong>{state.operation.operationId}</strong> · FAILED</p>
          {state.operation.error && <ErrorDetails error={state.operation.error} />}
          {failure?.(state.operation)}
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
          <p><strong>Outcome not confirmed</strong>{state.operationId ? ` for ${state.operationId}` : ''}.</p>
          <p>{state.message}. Idempotency key: <code>{state.key}</code></p>
          {state.operationId && onResume && <Button type="button" size="sm" variant="outline" onClick={onResume}>Resume lookup</Button>}
          {!state.operationId && onRetry && <Button type="button" size="sm" variant="outline" onClick={onRetry}>Retry with the same key</Button>}
        </>
      )}
    </Note>
  );
}

// Cursor pager: cursors are not snapshots and there are no totals.
export function Pager({ hasPrevious, next, onFirst, onNext, end = 'End of list' }: {
  hasPrevious: boolean;
  next: string | null | undefined;
  onFirst: () => void;
  onNext: (cursor: string) => void;
  end?: string;
}) {
  return (
    <Toolbar>
      {hasPrevious && <Button type="button" variant="outline" size="sm" onClick={onFirst}>First page</Button>}
      {next ? (
        <Button type="button" variant="outline" size="sm" onClick={() => onNext(next)}>Next page <span aria-hidden="true">→</span></Button>
      ) : (
        <Hint>{end}</Hint>
      )}
    </Toolbar>
  );
}

export function Loading({ label = 'Loading…' }: { label?: string }) {
  return <Hint className="animate-pulse">{label}</Hint>;
}

// At narrow widths a table becomes labelled rows: every cell shows its
// column name from data-label.
export const stackedTable = 'max-sm:[&_thead]:sr-only max-sm:[&_tr]:block max-sm:[&_tr]:py-2 max-sm:[&_td]:flex max-sm:[&_td]:items-baseline max-sm:[&_td]:gap-3 max-sm:[&_td]:py-0.5 max-sm:[&_td]:whitespace-normal max-sm:[&_td]:before:w-28 max-sm:[&_td]:before:shrink-0 max-sm:[&_td]:before:text-xs max-sm:[&_td]:before:font-sans max-sm:[&_td]:before:font-semibold max-sm:[&_td]:min-w-0 max-sm:[&_td]:[overflow-wrap:anywhere] max-sm:[&_td]:before:text-muted-foreground max-sm:[&_td]:before:content-[attr(data-label)]';

export function useMediaQuery(query: string) {
  const [matches, setMatches] = useState(() => typeof window !== 'undefined' && window.matchMedia(query).matches);
  useEffect(() => {
    const list = window.matchMedia(query);
    const update = () => setMatches(list.matches);
    update();
    list.addEventListener('change', update);
    return () => list.removeEventListener('change', update);
  }, [query]);
  return matches;
}

// Engine IDs are long; tables show a truncated form and keep the full value
// as text (for assistive technology and copy) and as a tooltip.
export function Ident({ value, className }: { value: string; className?: string }) {
  return <span title={value} className={cn('inline-block max-w-[24ch] truncate align-bottom', className)}>{value}</span>;
}
