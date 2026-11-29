import { useEffect, useState, type FormEvent } from 'react';
import { Link, useParams } from 'react-router';
import { apiPath, getJSON, type ErrorObject } from '../api';
import { useCommand } from '../command';
import { ErrorNote, Receipt, StatusBadge, Time } from '../components';
import { useResource } from '../resource';
import type { TaskSummary } from './TasksPage';

type Component = {
  type: string;
  id?: string;
  key?: string;
  label?: string;
  text?: string;
  value?: string | null;
  values?: { label: string; value: string }[];
  action?: string;
  layout?: { row?: string; columns?: number | null };
};

type TaskView = TaskSummary & {
  formId: string;
  components: Component[];
  closedAt: string | null;
  reason: string | null;
};

// Renders the saved, resolved form view exactly as stored: no FEEL, no HTML.
export function TaskPage() {
  const { taskId = '' } = useParams();
  const task = useResource(signal => getJSON<TaskView>(apiPath('tasks', taskId), signal), [taskId]);
  const [values, setValues] = useState<Record<string, string | null>>({});
  const [loadedFor, setLoadedFor] = useState<string>();
  const command = useCommand('complete', () => task.reload());

  // Initialise the draft once per task; later reloads never overwrite entries.
  useEffect(() => {
    if (!task.data || loadedFor === task.data.taskId) return;
    const initial: Record<string, string | null> = {};
    for (const component of task.data.components) {
      if ((component.type === 'select' || component.type === 'textfield') && component.key) {
        initial[component.key] = component.value ?? null;
      }
    }
    setValues(initial);
    setLoadedFor(task.data.taskId);
  }, [task.data, loadedFor]);

  const submit = (event: FormEvent) => {
    event.preventDefault();
    const fields: Record<string, string> = {};
    for (const [key, value] of Object.entries(values)) {
      if (value !== null) fields[key] = value;
    }
    void command.submit(`${apiPath('tasks', taskId)}/complete`, JSON.stringify({ fields }));
  };

  const fieldErrors = new Map<string, string>();
  const failure: ErrorObject | undefined = command.state.phase === 'failed' ? command.state.operation.error : undefined;
  if (failure && Array.isArray(failure.details?.fields)) {
    for (const item of failure.details!.fields as { key: string; reason: string }[]) fieldErrors.set(item.key, item.reason);
  }

  const view = task.data;
  const rows: Component[][] = [];
  for (const component of view?.components ?? []) {
    const last = rows[rows.length - 1];
    if (last && component.layout?.row && last[0].layout?.row === component.layout.row) last.push(component);
    else rows.push([component]);
  }
  const open = view?.status === 'OPEN';

  return (
    <section>
      <p className="crumbs"><Link to="/tasks">Tasks</Link> / {taskId}</p>
      <h1>Task {taskId} {view && <StatusBadge status={view.status} />}</h1>
      <ErrorNote error={task.error} onRetry={() => void task.reload()} />
      {view && (
        <>
          <p className="muted">
            {view.elementId} · instance {view.instanceId} · v{view.version} · created <Time value={view.createdAt} />
            {' · due '}<Time value={view.dueAt} empty="no deadline" />
            {view.closedAt && <> · closed <Time value={view.closedAt} />{view.reason ? ` (${view.reason})` : ''}</>}
          </p>
          <form className="card task-form" onSubmit={submit} aria-label={`Form ${view.formId}`}>
            {rows.map((row, index) => (
              <div className="form-row" key={index}>
                {row.map((component, position) => (
                  <FormComponent
                    key={component.id ?? position}
                    component={component}
                    value={component.key ? values[component.key] ?? null : null}
                    error={component.key ? fieldErrors.get(component.key) : undefined}
                    disabled={!open || command.busy}
                    onChange={value => component.key && setValues(current => ({ ...current, [component.key!]: value }))}
                  />
                ))}
              </div>
            ))}
            {!open && <p className="muted">This task is {view.status.toLowerCase()}; the form is read-only.</p>}
          </form>
        </>
      )}
      <Receipt
        state={command.state}
        success={() => <p>Task completed. <Link to="/tasks">Back to open tasks</Link></p>}
        onResume={command.resume}
        onRetry={command.retry}
      />
    </section>
  );
}

function FormComponent({ component, value, error, disabled, onChange }: {
  component: Component;
  value: string | null;
  error?: string;
  disabled: boolean;
  onChange: (value: string | null) => void;
}) {
  const id = `field-${component.id ?? component.key}`;
  const described = error ? `${id}-error` : undefined;
  const style = component.layout?.columns ? { flex: `${component.layout.columns} 1 0` } : undefined;
  switch (component.type) {
    case 'text':
      return <p className="form-text" style={style}>{component.text ?? ''}</p>;
    case 'select':
      return (
        <div className="field" style={style}>
          <label htmlFor={id}>{component.label ?? component.key}</label>
          <select id={id} value={value ?? ''} disabled={disabled} aria-invalid={Boolean(error)} aria-describedby={described}
            onChange={event => onChange(event.target.value === '' ? null : event.target.value)}>
            {value === null && <option value="">Choose…</option>}
            {(component.values ?? []).map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
          </select>
          {error && <p id={described} className="field-error">{error}</p>}
        </div>
      );
    case 'textfield':
      return (
        <div className="field" style={style}>
          <label htmlFor={id}>{component.label ?? component.key}</label>
          <input id={id} type="text" value={value ?? ''} disabled={disabled} aria-invalid={Boolean(error)} aria-describedby={described}
            onChange={event => onChange(event.target.value)} />
          {error && <p id={described} className="field-error">{error}</p>}
        </div>
      );
    case 'button':
      return (
        <div className="field field-button" style={style}>
          <button type="submit" disabled={disabled}>{component.label ?? 'Submit'}</button>
        </div>
      );
    default:
      return <p className="muted" style={style}>Unsupported component {component.type}</p>;
  }
}
