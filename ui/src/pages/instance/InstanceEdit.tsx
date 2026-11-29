import { useEffect, useMemo } from 'react';
import { Link, useNavigate } from 'react-router';
import { Plus, Save, Trash2 } from 'lucide-react';
import { apiPath, isPlainObject, jsonText, parseExact } from '@/lib/api';
import { Hint, Loading, Note, Receipt, stackedTable, Toolbar } from '@/components/app/common';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table';
import { useInstanceContext } from './InstanceLayout';
import { buildPatch, shown, type Draft, type Patch } from './draft';

// Screen 13 (edit) and 14 (conflict).
export function InstanceEdit() {
  const { instanceId, instance, draft, setDraft, edit } = useInstanceContext();
  const navigate = useNavigate();
  const data = instance.data;
  const base = `/instances/${encodeURIComponent(instanceId)}`;

  // A deep link or reload opens the editor on the committed copy.
  useEffect(() => {
    if (!draft && data && edit.state.phase === 'idle' && (data.status === 'RUNNING' || data.status === 'INCIDENT')) {
      setDraft({ baseRevision: data.revision, baseVariables: data.variables, sets: [{ key: '', json: '' }], unsets: [''] });
    }
  }, [draft, data, edit.state.phase, setDraft]);

  const patch = useMemo((): { ok: Patch } | { error: string } | null => {
    if (!draft) return null;
    try {
      return { ok: buildPatch(draft) };
    } catch (error) {
      return { error: error instanceof Error ? error.message : String(error) };
    }
  }, [draft]);

  if (!data) return instance.isPending ? <Loading /> : null;

  const receipt = (
    <Receipt state={edit.state} onResume={edit.resume} onRetry={edit.retry}
      success={operation => <p>Variables saved at r{String(operation.result?.revision ?? '')}. <Link className="underline" to={base}>Back to overview</Link></p>}
      failure={operation => operation.error?.code === 'REVISION_CONFLICT' ? <p>The draft was not applied.</p> : undefined} />
  );

  if (!draft) {
    return (
      <div className="space-y-4">
        {receipt}
        {data.status === 'COMPLETED' && <Note tone="info">Completed instances are read-only.</Note>}
        <Toolbar><Button asChild variant="outline"><Link to={base}>Back to overview</Link></Button></Toolbar>
      </div>
    );
  }

  if (draft.conflict) return <><ConflictView draft={draft} />{receipt}</>;

  const update = (next: Partial<Draft>) => setDraft({ ...draft, ...next });
  const suffix = (index: number) => (index === 0 ? '' : ` ${index + 1}`);
  const save = () => {
    if (!patch || !('ok' in patch)) return;
    void edit.submit(`${apiPath('instances', instanceId)}/variables`, patch.ok.body);
  };
  const stale = data.revision !== draft.baseRevision;

  const setRow = (index: number, next: Partial<Draft['sets'][number]>) =>
    update({ sets: draft.sets.map((item, i) => (i === index ? { ...item, ...next } : item)) });

  return (
    <form className="space-y-4" onSubmit={event => { event.preventDefault(); save(); }}>
      <div className="space-y-1">
        <h2 className="flex flex-wrap items-center gap-2 font-semibold">Change variables <Badge variant="outline">Base r{draft.baseRevision}</Badge></h2>
        <Hint>Patch selected root keys. All other keys stay unchanged. Values are JSON: <code>125</code> is a number, <code>"125"</code> is text.</Hint>
      </div>
      {stale && <Note tone="warn">The instance is now at r{data.revision}; saving this draft will conflict.</Note>}
      <Table className={stackedTable}>
        <TableHeader>
          <TableRow>
            <TableHead>Key</TableHead>
            <TableHead>Current JSON</TableHead>
            <TableHead>Action</TableHead>
            <TableHead>New JSON</TableHead>
            <TableHead><span className="sr-only">Remove</span></TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {draft.sets.map((row, index) => (
            <TableRow key={`set-${index}`}>
              <TableCell data-label="Key">
                <Input aria-label={`Set key${suffix(index)}`} value={row.key} autoComplete="off" className="min-w-28 font-mono"
                  onChange={event => setRow(index, { key: event.target.value })} />
              </TableCell>
              <TableCell data-label="Current JSON" className="font-mono text-muted-foreground">{current(draft, row.key)}</TableCell>
              <TableCell data-label="Action">Set</TableCell>
              <TableCell data-label="New JSON">
                <Input aria-label={`New JSON${suffix(index)}`} value={row.json} autoComplete="off" className="min-w-28 font-mono"
                  onChange={event => setRow(index, { json: event.target.value })} />
              </TableCell>
              <TableCell>
                <Button type="button" variant="ghost" size="icon-sm" aria-label={`Remove set row${suffix(index)}`}
                  onClick={() => update({ sets: draft.sets.filter((_, i) => i !== index) })}><Trash2 aria-hidden="true" /></Button>
              </TableCell>
            </TableRow>
          ))}
          {draft.unsets.map((key, index) => (
            <TableRow key={`unset-${index}`}>
              <TableCell data-label="Key">
                <Input aria-label={`Unset key${suffix(index)}`} value={key} autoComplete="off" className="min-w-28 font-mono"
                  onChange={event => update({ unsets: draft.unsets.map((item, i) => (i === index ? event.target.value : item)) })} />
              </TableCell>
              <TableCell data-label="Current JSON" className="font-mono text-muted-foreground">{current(draft, key)}</TableCell>
              <TableCell data-label="Action">Unset</TableCell>
              <TableCell data-label="New JSON" className="text-muted-foreground">(removed)</TableCell>
              <TableCell>
                <Button type="button" variant="ghost" size="icon-sm" aria-label={`Remove unset row${suffix(index)}`}
                  onClick={() => update({ unsets: draft.unsets.filter((_, i) => i !== index) })}><Trash2 aria-hidden="true" /></Button>
              </TableCell>
            </TableRow>
          ))}
        </TableBody>
      </Table>
      <Toolbar>
        <Button type="button" variant="outline" size="sm" onClick={() => update({ sets: [...draft.sets, { key: '', json: '' }] })}>
          <Plus aria-hidden="true" />Set key
        </Button>
        <Button type="button" variant="outline" size="sm" onClick={() => update({ unsets: [...draft.unsets, ''] })}>
          <Plus aria-hidden="true" />Unset key
        </Button>
      </Toolbar>
      {patch && 'ok' in patch && (
        <p className="rounded-md border bg-muted/40 p-2 font-mono text-xs break-all">
          set: {`{${patch.ok.set.map(([key, value]) => `${JSON.stringify(key)}:${value}`).join(',')}}`}{'    '}unset: {JSON.stringify(patch.ok.unset)}
        </p>
      )}
      {patch && 'error' in patch && draftTouched(draft) && <Note tone="error" role="alert">{patch.error}</Note>}
      {receipt}
      <Toolbar>
        <Button type="submit" disabled={edit.busy || !patch || !('ok' in patch)}><Save aria-hidden="true" />Save against r{draft.baseRevision}</Button>
        <Button type="button" variant="outline" disabled={edit.busy} onClick={() => { setDraft(null); navigate(base); }}>Discard draft</Button>
      </Toolbar>
    </form>
  );
}

function draftTouched(draft: Draft) {
  return draft.sets.some(row => row.key.trim() || row.json.trim()) || draft.unsets.some(key => key.trim());
}

function current(draft: Draft, key: string) {
  return key.trim() ? shown(draft.baseVariables, key.trim()) : '';
}

function ConflictView({ draft }: { draft: Draft }) {
  const { instanceId, instance, setDraft, edit } = useInstanceContext();
  const navigate = useNavigate();
  const conflict = draft.conflict!;
  const server = conflict.server;
  const serverRevision = conflict.currentRevision ?? server.revision;
  const sets = new Map<string, string>();
  for (const row of draft.sets) {
    const key = row.key.trim();
    if (!key) continue;
    try {
      sets.set(key, jsonText(parseExact(row.json.trim())));
    } catch {
      sets.set(key, row.json.trim());
    }
  }
  const unsets = new Set(draft.unsets.map(key => key.trim()).filter(Boolean));
  const keys = new Set<string>([...sets.keys(), ...unsets]);
  const serverVariables = isPlainObject(server.variables) ? server.variables : {};
  for (const key of new Set([...Object.keys(draft.baseVariables), ...Object.keys(serverVariables)])) {
    if (shown(draft.baseVariables, key) !== shown(serverVariables, key)) keys.add(key);
  }
  const editable = server.status === 'RUNNING' || server.status === 'INCIDENT';
  const review = () => {
    edit.reset();
    setDraft({ ...draft, baseRevision: server.revision, baseVariables: serverVariables, conflict: undefined });
  };

  return (
    <section aria-label="Edit conflict" className="space-y-3 rounded-lg border border-destructive/40 bg-destructive/5 p-4">
      <div className="flex flex-wrap items-center gap-2">
        <h2 className="font-semibold">Someone changed this instance</h2>
        <Badge variant="outline">No write applied</Badge>
      </div>
      <p className="text-sm">
        <code>{conflict.operationId}</code> failed: <code>REVISION_CONFLICT</code>. You edited r{draft.baseRevision}; the server now shows r{serverRevision}.
      </p>
      <Hint>Compare the values and decide again; the draft is never re-sent automatically.</Hint>
      <div className="overflow-x-auto">
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead>Key</TableHead>
              <TableHead>Base r{draft.baseRevision}</TableHead>
              <TableHead>Your draft</TableHead>
              <TableHead>Server r{serverRevision}</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {[...keys].sort().map(key => (
              <TableRow key={key}>
                <TableCell className="font-mono">{key}</TableCell>
                <TableCell className="font-mono">{shown(draft.baseVariables, key)}</TableCell>
                <TableCell className="font-mono">{sets.get(key) ?? (unsets.has(key) ? '(unset)' : '(unchanged)')}</TableCell>
                <TableCell className="font-mono">{shown(serverVariables, key)}</TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      </div>
      <Toolbar>
        {editable && <Button type="button" onClick={review} disabled={instance.isFetching && !instance.data}>Review new edit on r{server.revision}</Button>}
        <Button type="button" variant="outline" onClick={() => { edit.reset(); setDraft(null); navigate(`/instances/${encodeURIComponent(instanceId)}`); }}>Discard draft</Button>
      </Toolbar>
    </section>
  );
}
