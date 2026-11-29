import { useState, type FormEvent } from 'react';
import { Link, useSearchParams } from 'react-router';
import { apiPath, getJSON, withQuery, type Page } from '../api';
import { ErrorNote, StatusBadge, Time } from '../components';
import { useResource } from '../resource';

type InstanceRow = {
  instanceId: string;
  processKey: string;
  version: number;
  status: string;
  revision: number;
  createdAt: string;
  endedAt: string | null;
};

const filterNames = ['processKey', 'version', 'status'] as const;

function filters(values: Record<typeof filterNames[number], string>) {
  const query = new URLSearchParams();
  for (const name of filterNames) {
    const value = values[name].trim();
    if (value) query.set(name, value);
  }
  return query;
}

// Filters live in the URL so that returning from an instance keeps them.
export function InstancesPage() {
  const [params, setParams] = useSearchParams();
  const applied = Object.fromEntries(filterNames.map(name => [name, params.get(name) ?? ''])) as Record<typeof filterNames[number], string>;
  const cursor = params.get('cursor') ?? '';
  const [draft, setDraft] = useState(applied);
  const instances = useResource(
    signal => getJSON<Page<InstanceRow>>(withQuery(apiPath('instances'), { ...applied, cursor }), signal),
    [applied.processKey, applied.version, applied.status, cursor],
  );

  const apply = (event: FormEvent) => {
    event.preventDefault();
    const next = filters(draft);
    // Re-applying unchanged filters on the first page is an explicit refresh.
    if (next.toString() === filters(applied).toString() && !cursor) void instances.reload();
    setParams(next);
  };
  const page = (value: string) => {
    const next = new URLSearchParams(params);
    if (value) next.set('cursor', value); else next.delete('cursor');
    setParams(next);
  };

  return (
    <section>
      <h1>Instances</h1>
      <form className="filters" onSubmit={apply}>
        <div className="field">
          <label htmlFor="filter-key">Process key</label>
          <input id="filter-key" value={draft.processKey} onChange={event => setDraft({ ...draft, processKey: event.target.value })} autoComplete="off" />
        </div>
        <div className="field">
          <label htmlFor="filter-version">Version</label>
          <input id="filter-version" inputMode="numeric" value={draft.version} placeholder="Any" onChange={event => setDraft({ ...draft, version: event.target.value })} />
        </div>
        <div className="field">
          <label htmlFor="filter-status">Status</label>
          <select id="filter-status" value={draft.status} onChange={event => setDraft({ ...draft, status: event.target.value })}>
            <option value="">Any</option>
            <option value="RUNNING">RUNNING</option>
            <option value="INCIDENT">INCIDENT</option>
            <option value="COMPLETED">COMPLETED</option>
          </select>
        </div>
        <button type="submit">Apply</button>
      </form>
      {instances.loading && <p className="muted" aria-live="polite">Loading…</p>}
      {instances.stale && <p className="warning">Showing the last page read; the refresh failed.</p>}
      <ErrorNote error={instances.error} onRetry={() => void instances.reload()} />
      {instances.data && (instances.data.items.length === 0 ? <p>No instances match these filters.</p> : (
        <table>
          <thead>
            <tr><th scope="col">Instance</th><th scope="col">Process key</th><th scope="col">Pin</th><th scope="col">Status</th><th scope="col">Revision</th><th scope="col">Created</th><th scope="col">Ended</th></tr>
          </thead>
          <tbody>
            {instances.data.items.map(row => (
              <tr key={row.instanceId}>
                <td><Link to={`/instances/${encodeURIComponent(row.instanceId)}`} state={{ from: params.toString() }}>{row.instanceId}</Link></td>
                <td>{row.processKey}</td>
                <td>v{row.version}</td>
                <td><StatusBadge status={row.status} /></td>
                <td>r{row.revision}</td>
                <td><Time value={row.createdAt} /></td>
                <td><Time value={row.endedAt} /></td>
              </tr>
            ))}
          </tbody>
        </table>
      ))}
      <div className="toolbar">
        {cursor && <button type="button" onClick={() => page('')}>First page</button>}
        {instances.data?.nextCursor && <button type="button" onClick={() => page(instances.data!.nextCursor!)}>Next page</button>}
      </div>
    </section>
  );
}
