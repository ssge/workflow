import { useEffect, useRef, useState, type FormEvent } from 'react';
import { Link, useSearchParams } from 'react-router';
import { apiPath, getJSON, objectText, type Page } from '../api';
import { useCommand } from '../command';
import { ErrorNote, Receipt, Time } from '../components';
import { useResource } from '../resource';

type Version = { processKey: string; version: number; label: string; createdAt: string };

// Without a definitions catalog API the operator looks a process key up.
export function DefinitionsPage() {
  const [params, setParams] = useSearchParams();
  const processKey = params.get('processKey') ?? '';
  const [lookup, setLookup] = useState(processKey);
  const [starting, setStarting] = useState(false);
  const startButton = useRef<HTMLButtonElement>(null);
  const versions = useResource(processKey ? async signal => {
    const items: Version[] = [];
    let cursor: string | null = null;
    // Read every page so the current head is shown even when it is not first.
    do {
      const query: string = cursor ? `?limit=200&cursor=${encodeURIComponent(cursor)}` : '?limit=200';
      const page: Page<Version> = await getJSON<Page<Version>>(`${apiPath('definitions', processKey, 'versions')}${query}`, signal);
      items.push(...page.items);
      cursor = page.nextCursor;
    } while (cursor);
    return items;
  } : null, [processKey]);

  const find = (event: FormEvent) => {
    event.preventDefault();
    const key = lookup.trim();
    if (!key) return;
    if (key === processKey) void versions.reload();
    else setParams({ processKey: key });
  };
  const head = versions.data?.find(version => version.label === 'CURRENT');

  return (
    <section>
      <h1>Definitions</h1>
      <div className="toolbar">
        <Link className="button" to="/definitions/deploy">Deploy bundle</Link>
      </div>
      <form className="filters" onSubmit={find}>
        <div className="field">
          <label htmlFor="definition-key">Process key</label>
          <input id="definition-key" value={lookup} onChange={event => setLookup(event.target.value)} autoComplete="off" />
        </div>
        <button type="submit" disabled={!lookup.trim()}>Find versions</button>
      </form>
      {versions.loading && <p className="muted" aria-live="polite">Loading…</p>}
      <ErrorNote error={versions.error} onRetry={() => void versions.reload()} />
      {processKey && versions.data && (
        <>
          <div className="section-head">
            <h2>{processKey}</h2>
            <button type="button" ref={startButton} className="primary" onClick={() => setStarting(true)} disabled={!head}>Start instance</button>
          </div>
          {versions.data.length === 0 ? <p>No versions published for this key.</p> : (
            <table>
              <thead>
                <tr><th scope="col">Version</th><th scope="col">Lifecycle</th><th scope="col">Published</th><th scope="col">Instances</th></tr>
              </thead>
              <tbody>
                {versions.data.map(version => (
                  <tr key={version.version}>
                    <td>v{version.version}</td>
                    <td>{version.label}</td>
                    <td><Time value={version.createdAt} /></td>
                    <td><Link to={`/instances?processKey=${encodeURIComponent(version.processKey)}&version=${version.version}`}>Instances of v{version.version}</Link></td>
                  </tr>
                ))}
              </tbody>
            </table>
          )}
          <p className="muted">Ascending version. Use the lifecycle label returned by the server.</p>
        </>
      )}
      {starting && head && (
        <StartDialog processKey={processKey} head={head.version} onClose={() => {
          setStarting(false);
          requestAnimationFrame(() => startButton.current?.focus());
        }} />
      )}
    </section>
  );
}

function StartDialog({ processKey, head, onClose }: { processKey: string; head: number; onClose: () => void }) {
  const ref = useRef<HTMLDialogElement>(null);
  const [variables, setVariables] = useState('');
  const [problem, setProblem] = useState<string>();
  const command = useCommand('start');
  useEffect(() => {
    const dialog = ref.current;
    if (dialog && !dialog.open) dialog.showModal();
    return () => dialog?.close();
  }, []);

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
    <dialog ref={ref} aria-labelledby="start-title" onCancel={event => { event.preventDefault(); if (!command.busy) onClose(); }}>
      <form onSubmit={submit}>
        <h2 id="start-title">Start instance</h2>
        <p className="muted">Starts {processKey} on the current head (last observed v{head}). The instance uses whatever version is current when it is created.</p>
        <label htmlFor="start-variables">Initial variables</label>
        <textarea id="start-variables" className="mono" rows={5} value={variables} placeholder='{"amount": 6}' spellCheck={false}
          aria-describedby="start-variables-help" disabled={command.busy} onChange={event => setVariables(event.target.value)} />
        <p id="start-variables-help" className="muted">JSON object, optional.</p>
        {problem && <p className="error" role="alert">{problem}</p>}
        <Receipt state={command.state} onResume={command.resume} onRetry={command.retry} success={operation => {
          const result = operation.result as { instanceId?: string; version?: number } | undefined;
          return result?.instanceId
            ? <p>Created <Link to={`/instances/${encodeURIComponent(result.instanceId)}`}>{result.instanceId}</Link> on v{result.version}.</p>
            : null;
        }} />
        <div className="toolbar">
          <button type="button" onClick={onClose} disabled={command.busy}>{command.state.phase === 'idle' ? 'Cancel' : 'Close'}</button>
          <button type="submit" className="primary" disabled={command.busy}>Start instance</button>
        </div>
      </form>
    </dialog>
  );
}

