import { useEffect, useState, type CSSProperties, type FormEvent } from 'react';
import { Link, useParams } from 'react-router';
import { useQuery } from '@tanstack/react-query';
import { apiPath, getTask, type ErrorObject, type FormComponent } from '@/lib/api';
import { useCommand } from '@/lib/command';
import { Time, ZoneName } from '@/lib/time';
import { ErrorNote, Heading, Hint, Loading, Receipt, Screen, StatusBadge } from '@/components/app/common';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select';

// Renders the saved, resolved form view exactly as stored: no FEEL, no HTML.
export function TaskPage() {
  const { taskId = '' } = useParams();
  const task = useQuery({ queryKey: ['task', taskId], queryFn: ({ signal }) => getTask(taskId, signal) });
  const [values, setValues] = useState<Record<string, string | null>>({});
  const [loadedFor, setLoadedFor] = useState<string>();
  const command = useCommand('complete', async () => { await task.refetch(); });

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
  const rows: FormComponent[][] = [];
  for (const component of view?.components ?? []) {
    const last = rows[rows.length - 1];
    if (last && component.layout?.row && last[0].layout?.row === component.layout.row) last.push(component);
    else rows.push([component]);
  }
  const open = view?.status === 'OPEN';

  return (
    <Screen crumbs={[{ label: 'Tasks', to: '/tasks' }, { label: taskId }]} role="Participant">
      <div className="space-y-1">
        <Heading>Task {taskId} {view && <StatusBadge status={view.status} />}</Heading>
        {view && (
          <>
            <Hint><code>{view.elementId}</code> · {view.processName ?? view.processKey} · {view.instanceId} · v{view.version}</Hint>
            <Hint>
              Due <Time value={view.dueAt} empty="no deadline" /> · created <Time value={view.createdAt} />
              {view.closedAt && <> · closed <Time value={view.closedAt} />{view.reason ? ` (${view.reason})` : ''}</>}
              {' · '}<ZoneName />
            </Hint>
          </>
        )}
      </div>
      <ErrorNote error={task.error} stale={Boolean(view)} onRetry={() => void task.refetch()} />
      {task.isPending && <Loading />}
      {view && (
        <form className="max-w-2xl space-y-4 rounded-md border bg-muted/40 p-4" onSubmit={submit} aria-label={`Form ${view.formId}`}>
          {rows.map((row, index) => (
            <div className="flex flex-wrap items-end gap-x-4 gap-y-3" key={index}>
              {row.map((component, position) => (
                <FormField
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
          {!open && <Hint>This task is {view.status.toLowerCase()}; the form is read-only.</Hint>}
        </form>
      )}
      <Receipt
        state={command.state}
        pendingLabel={command.state.phase === 'pending' ? 'Pending: submitted, not yet completed' : undefined}
        success={() => <p>Task completed. <Link className="underline" to="/tasks">Back to open tasks</Link></p>}
        onResume={command.resume}
        onRetry={command.retry}
      />
    </Screen>
  );
}

function FormField({ component, value, error, disabled, onChange }: {
  component: FormComponent;
  value: string | null;
  error?: string;
  disabled: boolean;
  onChange: (value: string | null) => void;
}) {
  const id = `field-${component.id ?? component.key}`;
  const described = error ? `${id}-error` : undefined;
  const columns = component.layout?.columns;
  const style: CSSProperties | undefined = columns ? { flex: `${columns} 1 0` } : undefined;
  const box = 'grid min-w-48 flex-1 gap-1.5';
  const message = error && <p id={described} className="text-sm text-destructive">{error}</p>;
  switch (component.type) {
    case 'text':
      return <p className="min-w-40 flex-1 whitespace-pre-wrap" style={style}>{component.text ?? ''}</p>;
    case 'select':
      return (
        <div className={box} style={style}>
          <Label htmlFor={id}>{component.label ?? component.key}</Label>
          <NativeSelect id={id} className="w-full" value={value ?? ''} disabled={disabled} aria-invalid={Boolean(error)} aria-describedby={described}
            onChange={event => onChange(event.target.value === '' ? null : event.target.value)}>
            {value === null && <NativeSelectOption value="">Choose…</NativeSelectOption>}
            {(component.values ?? []).map(option => <NativeSelectOption key={option.value} value={option.value}>{option.label}</NativeSelectOption>)}
          </NativeSelect>
          {message}
        </div>
      );
    case 'textfield':
      return (
        <div className={box} style={style}>
          <Label htmlFor={id}>{component.label ?? component.key}</Label>
          <Input id={id} type="text" value={value ?? ''} disabled={disabled} aria-invalid={Boolean(error)} aria-describedby={described}
            onChange={event => onChange(event.target.value)} />
          {message}
        </div>
      );
    case 'button':
      return (
        <div className="flex basis-full" style={style}>
          <Button type="submit" disabled={disabled}>{component.label ?? 'Submit'}</Button>
        </div>
      );
    default:
      return <Hint className="flex-1">Unsupported component {component.type}</Hint>;
  }
}
