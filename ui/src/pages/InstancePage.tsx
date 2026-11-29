import { useEffect, useRef, useState, type KeyboardEvent } from 'react';
import { Link, useLocation, useParams } from 'react-router';
import { apiPath, getInstance, getJSON, jsonText, type Instance, type Operation, type Page } from '../api';
import { useCommand } from '../command';
import { ErrorNote, Receipt, StatusBadge, Time } from '../components';
import { useResource } from '../resource';
import { VariableEditor, type Draft } from './VariableEditor';

type Tab = 'overview' | 'history';

export function InstancePage() {
  const { instanceId = '' } = useParams();
  const location = useLocation();
  const from = (location.state as { from?: string } | null)?.from;
  const instance = useResource(signal => getInstance(instanceId, signal), [instanceId]);
  const [tab, setTab] = useState<Tab>('overview');
  const [draft, setDraft] = useState<Draft | null>(null);
  const [retrying, setRetrying] = useState(false);
  const retryButton = useRef<HTMLButtonElement>(null);
  const retry = useCommand('retry', () => instance.reload());
  // Owned here, not by the editor, so switching tabs never drops a pending edit.
  const edit = useCommand('edit', async (operation: Operation) => {
    if (operation.status === 'SUCCEEDED') {
      await instance.reload();
      setDraft(null);
      return;
    }
    if (operation.error?.code === 'REVISION_CONFLICT') {
      const server = await getInstance(instanceId);
      const reported = operation.error.details?.currentRevision;
      setDraft(current => current && {
        ...current,
        conflict: { operationId: operation.operationId, currentRevision: typeof reported === 'number' ? reported : undefined, server },
      });
    }
    await instance.reload();
  });

  useEffect(() => {
    setTab('overview');
    setDraft(null);
    setRetrying(false);
  }, [instanceId]);

  const activate = (next: Tab) => {
    setTab(next);
    if (next === 'overview') void instance.reload();
  };

  const data = instance.data;
  const editable = data && (data.status === 'RUNNING' || data.status === 'INCIDENT');
  const openEditor = () => {
    if (!data) return;
    retry.reset();
    edit.reset();
    setDraft({ baseRevision: data.revision, baseVariables: data.variables, sets: [{ key: '', json: '' }], unsets: [''] });
  };
  const closeRetry = () => {
    setRetrying(false);
    requestAnimationFrame(() => retryButton.current?.focus());
  };
  const confirmRetry = (revision: number) => {
    setRetrying(false);
    void retry.submit(`${apiPath('instances', instanceId)}/retry`, JSON.stringify({ expectedRevision: revision }));
  };

  return (
    <section>
      <p className="crumbs"><Link to={from ? `/instances?${from}` : '/instances'}>Instances</Link> / {instanceId}</p>
      <h1>{instanceId} {data && <StatusBadge status={data.status} />}</h1>
      {data && (
        <p className="muted">
          {data.processKey} · pinned v{data.version} · r{data.revision} · created <Time value={data.createdAt} />
          {data.endedAt && <> · ended <Time value={data.endedAt} /></>}
        </p>
      )}
      <ErrorNote error={instance.error} onRetry={() => void instance.reload()} />
      <Tabs tab={tab} onChange={activate} />
      {tab === 'overview' && (
        <div role="tabpanel" id="panel-overview" aria-labelledby="tab-overview">
          {data && (
            <>
              {data.status === 'INCIDENT' && data.incident && (
                <div className="incident card">
                  <p><strong>{data.incident.code}</strong> at {data.incident.elementId}</p>
                  <p>{data.incident.message}</p>
                  <button type="button" ref={retryButton} onClick={() => setRetrying(true)} disabled={retry.busy || edit.busy}>Retry incident</button>
                </div>
              )}
              <h2>Committed variables</h2>
              <pre className="json">{jsonText(data.variables, 2)}</pre>
              <div className="toolbar">
                {editable && !draft && <button type="button" onClick={openEditor} disabled={retry.busy || edit.busy}>Edit variables</button>}
                <Link to={`/tasks?instanceId=${encodeURIComponent(data.instanceId)}`}>Inspect tasks</Link>
                <button type="button" onClick={() => void instance.reload()} disabled={instance.loading}>Refresh</button>
              </div>
              <Receipt state={retry.state} onResume={retry.resume} onRetry={retry.retry}
                success={operation => <p>Retried; now at r{String(operation.result?.revision ?? '')}. The step may raise a new incident.</p>} />
              <Receipt state={edit.state} onResume={edit.resume} onRetry={edit.retry}
                success={operation => <p>Variables saved at r{String(operation.result?.revision ?? '')}.</p>} />
            </>
          )}
          {draft && (
            <VariableEditor
              draft={draft}
              busy={edit.busy}
              onChange={setDraft}
              onClose={() => { setDraft(null); edit.reset(); }}
              onSave={body => void edit.submit(`${apiPath('instances', instanceId)}/variables`, body)}
            />
          )}
        </div>
      )}
      {tab === 'history' && (
        <div role="tabpanel" id="panel-history" aria-labelledby="tab-history">
          <History instanceId={instanceId} />
        </div>
      )}
      {retrying && data && (
        <RetryDialog instance={data} onCancel={closeRetry} onConfirm={() => confirmRetry(data.revision)} />
      )}
    </section>
  );
}

function Tabs({ tab, onChange }: { tab: Tab; onChange: (tab: Tab) => void }) {
  const tabs: [Tab, string][] = [['overview', 'Overview'], ['history', 'History']];
  const onKey = (event: KeyboardEvent) => {
    if (event.key !== 'ArrowRight' && event.key !== 'ArrowLeft') return;
    const index = tabs.findIndex(([id]) => id === tab);
    const next = tabs[(index + (event.key === 'ArrowRight' ? 1 : tabs.length - 1)) % tabs.length][0];
    onChange(next);
    document.getElementById(`tab-${next}`)?.focus();
  };
  return (
    <div role="tablist" aria-label="Instance views" className="tabs" onKeyDown={onKey}>
      {tabs.map(([id, label]) => (
        <button key={id} id={`tab-${id}`} type="button" role="tab" aria-selected={tab === id} aria-controls={`panel-${id}`}
          tabIndex={tab === id ? 0 : -1} onClick={() => onChange(id)}>{label}</button>
      ))}
    </div>
  );
}

type HistoryEntry = { instanceId: string; revision: number; kind: string; elementId?: string; at: string; fromVersion?: number; toVersion?: number };

// Loaded on every activation; pages are appended in revision order.
function History({ instanceId }: { instanceId: string }) {
  const [cursor, setCursor] = useState<string | null>(null);
  const [entries, setEntries] = useState<HistoryEntry[]>([]);
  const page = useResource(signal => {
    const query = new URLSearchParams();
    if (cursor) query.set('cursor', cursor);
    const suffix = query.toString() ? `?${query}` : '';
    return getJSON<Page<HistoryEntry>>(`${apiPath('instances', instanceId, 'history')}${suffix}`, signal);
  }, [instanceId, cursor]);
  useEffect(() => {
    if (!page.data) return;
    const items = page.data.items;
    setEntries(current => (cursor ? [...current, ...items] : items));
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [page.data]);

  return (
    <>
      <h2>Transition history</h2>
      <ErrorNote error={page.error} onRetry={() => void page.reload()} />
      {entries.length === 0 && page.data && <p>No transitions recorded.</p>}
      {entries.length > 0 && (
        <table>
          <thead>
            <tr><th scope="col">Rev</th><th scope="col">Time</th><th scope="col">Kind</th><th scope="col">Element</th><th scope="col">Versions</th></tr>
          </thead>
          <tbody>
            {entries.map(entry => (
              <tr key={entry.revision}>
                <td>r{entry.revision}</td>
                <td><Time value={entry.at} /></td>
                <td>{entry.kind}</td>
                <td>{entry.elementId ?? ''}</td>
                <td>{entry.fromVersion !== undefined ? `v${entry.fromVersion} → v${entry.toVersion}` : ''}</td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
      <div className="toolbar">
        {page.data?.nextCursor && <button type="button" onClick={() => setCursor(page.data!.nextCursor)}>Later entries</button>}
        {page.data && !page.data.nextCursor && <span className="muted">End of currently recorded history.</span>}
      </div>
    </>
  );
}

function RetryDialog({ instance, onCancel, onConfirm }: { instance: Instance; onCancel: () => void; onConfirm: () => void }) {
  const ref = useRef<HTMLDialogElement>(null);
  useEffect(() => {
    const dialog = ref.current;
    if (dialog && !dialog.open) dialog.showModal();
    return () => dialog?.close();
  }, []);
  return (
    <dialog ref={ref} aria-labelledby="retry-title" aria-describedby="retry-body" onCancel={event => { event.preventDefault(); onCancel(); }}>
      <h2 id="retry-title">Retry incident</h2>
      <div id="retry-body">
        <p>Re-run the failed step {instance.incident?.elementId} on {instance.instanceId} using the variables committed at r{instance.revision}.</p>
        <p className="muted">Deadlines do not move. An overdue timer may become eligible immediately.</p>
      </div>
      <div className="toolbar">
        <button type="button" autoFocus onClick={onCancel}>Cancel</button>
        <button type="button" className="primary" onClick={onConfirm}>Retry against r{instance.revision}</button>
      </div>
    </dialog>
  );
}

