import { useEffect, useState } from 'react';
import { Link, Outlet, useLocation, useNavigate, useOutletContext, useParams } from 'react-router';
import { useQuery, useQueryClient, type UseQueryResult } from '@tanstack/react-query';
import { RefreshCw, RotateCcw, SquarePen } from 'lucide-react';
import { apiPath, getInstance, jsonText, type Instance, type Operation } from '@/lib/api';
import { useCommand } from '@/lib/command';
import { Time, ZoneHint } from '@/lib/time';
import { ErrorNote, Heading, Hint, Loading, Note, Receipt, Screen, StatusBadge, Toolbar, type Crumb } from '@/components/app/common';
import { Button } from '@/components/ui/button';
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs';
import {
  AlertDialog, AlertDialogAction, AlertDialogCancel, AlertDialogContent, AlertDialogDescription,
  AlertDialogFooter, AlertDialogHeader, AlertDialogTitle, AlertDialogTrigger,
} from '@/components/ui/alert-dialog';
import { bpmnPath } from '@/pages/DefinitionsPage';
import type { Draft } from './draft';

export type InstanceContext = {
  instanceId: string;
  instance: UseQueryResult<Instance>;
  draft: Draft | null;
  setDraft: (draft: Draft | null) => void;
  openEditor: () => void;
  edit: ReturnType<typeof useCommand>;
  retry: ReturnType<typeof useCommand>;
};

export function useInstanceContext() {
  return useOutletContext<InstanceContext>();
}

const tabs = [['overview', 'Overview'], ['history', 'History'], ['diagram', 'Diagram']] as const;

// Screens 10-15 share this frame. The draft and both commands live here, so
// switching tabs never drops a pending command or an unsaved edit.
export function InstanceLayout() {
  const { instanceId = '' } = useParams();
  const location = useLocation();
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const [listFilter] = useState((location.state as { from?: string } | null)?.from);
  const instance = useQuery({ queryKey: ['instance', instanceId], queryFn: ({ signal }) => getInstance(instanceId, signal) });
  const [draft, setDraft] = useState<Draft | null>(null);
  const base = `/instances/${encodeURIComponent(instanceId)}`;

  const refreshReads = async () => {
    await Promise.all([
      instance.refetch(),
      queryClient.invalidateQueries({ queryKey: ['history', instanceId] }),
      queryClient.invalidateQueries({ queryKey: ['positions', instanceId] }),
    ]);
  };
  const retry = useCommand('retry', refreshReads);
  const edit = useCommand('edit', async (operation: Operation) => {
    if (operation.status === 'SUCCEEDED') {
      await refreshReads();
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
    await refreshReads();
  });

  useEffect(() => {
    setDraft(null);
  }, [instanceId]);

  const openEditor = () => {
    const data = instance.data;
    if (!data) return;
    retry.reset();
    edit.reset();
    setDraft({ baseRevision: data.revision, baseVariables: data.variables, sets: [{ key: '', json: '' }], unsets: [''] });
    navigate(`${base}/edit`);
  };

  const segment = location.pathname.replace(/\/+$/, '').split('/').pop();
  const tab = segment === 'history' || segment === 'diagram' || segment === 'edit' ? segment : 'overview';
  const crumbs: Crumb[] = [
    { label: 'Instances', to: listFilter ? `/instances?${listFilter}` : '/instances' },
    { label: instanceId, to: tab === 'overview' ? undefined : base },
  ];
  if (tab !== 'overview') crumbs.push({ label: tab === 'edit' ? 'Edit variables' : tab === 'history' ? 'History' : 'Diagram' });
  const data = instance.data;
  const context: InstanceContext = { instanceId, instance, draft, setDraft, openEditor, edit, retry };

  return (
    <Screen crumbs={crumbs} role="Operator">
      <div className="space-y-1">
        <Heading>{instanceId} {data && <StatusBadge status={data.status} />}</Heading>
        {data && (
          <>
            <Hint>
              {data.processKey} · <Link className="text-primary underline" to={bpmnPath(data.processKey, data.version)} title="Open the BPMN of this exact version">pinned v{data.version}</Link> · r{data.revision}
            </Hint>
            <div className="flex flex-wrap items-center gap-x-2 gap-y-1 text-sm text-muted-foreground">
              <span>Created <Time value={data.createdAt} />{data.endedAt && <> · ended <Time value={data.endedAt} /></>}</span>
              <ZoneHint exactToggle prefix="·" />
            </div>
          </>
        )}
      </div>
      <ErrorNote error={instance.error} stale={Boolean(data)} onRetry={() => void instance.refetch()} />
      <Tabs value={tab} onValueChange={value => navigate(`${base}${value === 'overview' ? '' : `/${value}`}`)}>
        <TabsList aria-label="Instance views">
          {tabs.map(([value, label]) => <TabsTrigger key={value} value={value} className="px-3">{label}</TabsTrigger>)}
        </TabsList>
        {tab === 'edit' ? <div className="pt-3"><Outlet context={context} /></div> : (
          <TabsContent value={tab} className="pt-3"><Outlet context={context} /></TabsContent>
        )}
      </Tabs>
    </Screen>
  );
}

// Screen 10 with the retry alert dialog (15) over it.
export function InstanceOverview() {
  const { instanceId, instance, retry, edit, openEditor } = useInstanceContext();
  const { refetch } = instance;
  useEffect(() => {
    void refetch();
  }, [refetch]);
  const data = instance.data;
  if (!data) return instance.isPending ? <Loading /> : null;
  const editable = data.status === 'RUNNING' || data.status === 'INCIDENT';
  const busy = retry.busy || edit.busy;

  return (
    <div className="space-y-4">
      {data.status === 'INCIDENT' && data.incident && (
        <Note tone="warn" className="space-y-2 py-3">
          <p className="font-semibold"><code>{data.incident.code}</code> at <code>{data.incident.elementId}</code></p>
          <p>{data.incident.message}</p>
          <RetryIncident instance={data} busy={busy}
            onConfirm={() => void retry.submit(`${apiPath('instances', instanceId)}/retry`, JSON.stringify({ expectedRevision: data.revision }))} />
        </Note>
      )}
      {data.status === 'COMPLETED' && <Note tone="success">Completed; the instance is read-only.</Note>}
      <Receipt state={retry.state} onResume={retry.resume} onRetry={retry.retry}
        success={operation => <p>Retried; now at r{String(operation.result?.revision ?? '')}. The step may raise a new incident.</p>} />
      <section aria-labelledby="committed-variables" className="space-y-1">
        <h2 id="committed-variables" className="text-sm font-semibold">Committed variables <span className="font-normal text-muted-foreground">at r{data.revision}</span></h2>
        <pre className="max-h-96 overflow-auto rounded-md border bg-muted/60 p-3 font-mono text-sm">{jsonText(data.variables, 2)}</pre>
      </section>
      <Toolbar>
        {editable && <Button type="button" variant="outline" onClick={openEditor} disabled={busy}><SquarePen aria-hidden="true" />Edit variables…</Button>}
        <Button asChild variant="outline"><Link to={`/tasks?instanceId=${encodeURIComponent(data.instanceId)}`}>Inspect tasks</Link></Button>
        <Button type="button" variant="outline" onClick={() => void instance.refetch()} disabled={instance.isFetching}><RefreshCw aria-hidden="true" />Refresh</Button>
      </Toolbar>
    </div>
  );
}

function RetryIncident({ instance, busy, onConfirm }: { instance: Instance; busy: boolean; onConfirm: () => void }) {
  const incident = instance.incident!;
  return (
    <AlertDialog>
      <AlertDialogTrigger asChild>
        <Button type="button" disabled={busy}><RotateCcw aria-hidden="true" />Retry incident…</Button>
      </AlertDialogTrigger>
      <AlertDialogContent className="[overflow-wrap:anywhere]">
        <AlertDialogHeader className="place-items-start text-left">
          <AlertDialogTitle>Retry incident at {incident.elementId}?</AlertDialogTitle>
          <AlertDialogDescription>
            Re-run the failed step on {instance.instanceId} using the variables committed at r{instance.revision}.
          </AlertDialogDescription>
        </AlertDialogHeader>
        <Note tone="warn">Incident: {incident.code} · {incident.message}</Note>
        <Hint>Deadlines do not move. An overdue timer may become eligible immediately.</Hint>
        <AlertDialogFooter>
          <AlertDialogCancel>Cancel</AlertDialogCancel>
          <AlertDialogAction onClick={onConfirm}>Retry against r{instance.revision}</AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}
