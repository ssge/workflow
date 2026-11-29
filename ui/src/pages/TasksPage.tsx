import { useState, type FormEvent } from 'react';
import { Link, useNavigate, useSearchParams } from 'react-router';
import { apiPath, getJSON, withQuery, type Page } from '../api';
import { ErrorNote, StatusBadge, Time } from '../components';
import { useResource } from '../resource';

export type TaskSummary = {
  taskId: string;
  instanceId: string;
  elementId: string;
  version: number;
  status: 'OPEN' | 'COMPLETED' | 'CANCELLED';
  createdAt: string;
  dueAt: string | null;
};

const statuses = ['OPEN', 'COMPLETED', 'CANCELLED'];

export function TasksPage() {
  const [params, setParams] = useSearchParams();
  const instanceId = params.get('instanceId') ?? '';
  const status = params.get('status') ?? 'OPEN';
  const cursor = params.get('cursor') ?? '';
  const navigate = useNavigate();
  const [lookup, setLookup] = useState('');
  const tasks = useResource(
    signal => getJSON<Page<TaskSummary>>(withQuery(apiPath('tasks'), { instanceId, status, cursor }), signal),
    [instanceId, status, cursor],
  );

  const open = (event: FormEvent) => {
    event.preventDefault();
    const id = lookup.trim();
    if (id) navigate(`/tasks/${encodeURIComponent(id)}`);
  };
  const update = (changes: Record<string, string>) => {
    const next = new URLSearchParams(params);
    for (const [name, value] of Object.entries(changes)) {
      if (value) next.set(name, value); else next.delete(name);
    }
    next.delete('cursor');
    if (changes.cursor) next.set('cursor', changes.cursor);
    setParams(next);
  };

  return (
    <section>
      <h1>{status === 'OPEN' ? 'Open tasks' : `${status.toLowerCase()} tasks`}</h1>
      <p className="muted">
        Shared queue, oldest first.
        {instanceId && <> Scoped to instance <Link to={`/instances/${encodeURIComponent(instanceId)}`}>{instanceId}</Link> · <button type="button" className="link" onClick={() => update({ instanceId: '', status: '' })}>Show all open tasks</button></>}
      </p>
      {instanceId && (
        <fieldset className="inline">
          <legend>Task status</legend>
          {statuses.map(value => (
            <label key={value}>
              <input type="radio" name="task-status" checked={status === value} onChange={() => update({ status: value === 'OPEN' ? '' : value })} /> {value}
            </label>
          ))}
        </fieldset>
      )}
      <div className="toolbar">
        <button type="button" onClick={() => void tasks.reload()} disabled={tasks.loading}>Refresh</button>
        {tasks.loading && <span className="muted" aria-live="polite">Loading…</span>}
      </div>
      {tasks.stale && <p className="warning">Showing the last page read; the refresh failed.</p>}
      <ErrorNote error={tasks.error} onRetry={() => void tasks.reload()} />
      {tasks.data && (tasks.data.items.length === 0 ? <p>No tasks match.</p> : (
        <table>
          <thead>
            <tr><th scope="col">Task</th><th scope="col">Element</th><th scope="col">Instance · pin</th><th scope="col">Status</th><th scope="col">Created</th><th scope="col">Due</th></tr>
          </thead>
          <tbody>
            {tasks.data.items.map(task => (
              <tr key={task.taskId}>
                <td><Link to={`/tasks/${encodeURIComponent(task.taskId)}`}>{task.taskId}</Link></td>
                <td>{task.elementId}</td>
                <td>{task.instanceId} · v{task.version}</td>
                <td><StatusBadge status={task.status} /></td>
                <td><Time value={task.createdAt} /></td>
                <td><Time value={task.dueAt} empty="No deadline" /></td>
              </tr>
            ))}
          </tbody>
        </table>
      ))}
      <div className="toolbar">
        {cursor && <button type="button" onClick={() => update({ cursor: '' })}>First page</button>}
        {tasks.data?.nextCursor && <button type="button" onClick={() => update({ cursor: tasks.data!.nextCursor! })}>Next page</button>}
      </div>
      <form className="card" onSubmit={open}>
        <h2>Open a task by ID</h2>
        <label htmlFor="task-lookup">Task ID</label>
        <div className="row">
          <input id="task-lookup" value={lookup} onChange={event => setLookup(event.target.value)} placeholder="e.g. t-91" autoComplete="off" />
          <button type="submit" disabled={!lookup.trim()}>Open task</button>
        </div>
      </form>
    </section>
  );
}
