import { useState } from 'react';
import { Link } from 'react-router';
import { useQuery } from '@tanstack/react-query';
import { List, RefreshCw } from 'lucide-react';
import { getPositions, type PositionState } from '@/lib/api';
import { BpmnCanvas, type CanvasMark } from '@/bpmn/BpmnCanvas';
import { describe, ElementList } from '@/bpmn/ElementList';
import { ErrorNote, Hint, Loading, Note } from '@/components/app/common';
import { Button } from '@/components/ui/button';
import { bpmnPath } from '@/pages/DefinitionsPage';
import { useBpmn, useModel } from '@/pages/DefinitionBpmnPage';
import { useInstanceContext } from './InstanceLayout';

const stateText: Record<PositionState, string> = {
  WAIT_TASK: 'waiting for task',
  WAIT_MESSAGE: 'waiting for message',
  WAIT_JOIN: 'parked at join',
  READY: 'ready to run',
};

// Screen 12: one committed positions snapshot drawn on the instance's pinned
// model. The text list is authoritative; the canvas is a projection of it.
export function InstanceDiagram() {
  const { instanceId } = useInstanceContext();
  const snapshot = useQuery({
    queryKey: ['positions', instanceId],
    queryFn: ({ signal }) => getPositions(instanceId, signal),
  });
  const positions = snapshot.data;
  const source = useBpmn(positions?.processKey, positions?.version);
  const { model, error: modelError } = useModel(source.data?.bpmnXml);
  const [selected, setSelected] = useState<string | null>(null);
  const [showList, setShowList] = useState(false);

  if (!positions) {
    return (
      <div className="space-y-3">
        <ErrorNote error={snapshot.error} onRetry={() => void snapshot.refetch()} />
        {snapshot.isPending && <Loading label="Loading positions…" />}
      </div>
    );
  }

  const marks: CanvasMark[] = positions.positions.map((position, index) => ({
    elementId: position.elementId, kind: 'active', badge: String(index + 1),
  }));
  if (positions.incidentElementId) marks.push({ elementId: positions.incidentElementId, kind: 'incident', badge: '!' });
  const drawn = (elementId: string) => model?.nodes.some(node => node.id === elementId && node.drawn);
  const unmapped = model?.hasDiagram ? marks.map(mark => mark.elementId).filter(elementId => !drawn(elementId)) : [];
  const stale = snapshot.isRefetchError;
  const node = model?.nodes.find(item => item.id === selected);
  const refresh = (
    <Button type="button" variant="outline" size="sm" onClick={() => void snapshot.refetch()} disabled={snapshot.isFetching}>
      <RefreshCw aria-hidden="true" />Refresh snapshot
    </Button>
  );

  return (
    <div className="space-y-3">
      <Hint>
        Snapshot observed at r{positions.revision} · drawn on <Link className="text-primary underline" to={bpmnPath(positions.processKey, positions.version)}>{positions.processKey} pinned v{positions.version}</Link>
        {stale && <span className="font-semibold text-warning-foreground"> (stale)</span>}
      </Hint>
      {stale && <ErrorNote error={snapshot.error} stale onRetry={() => void snapshot.refetch()} />}
      <ErrorNote error={source.error} onRetry={() => void source.refetch()} />
      {modelError && <Note tone="warn" role="alert">The pinned model could not be read ({modelError}). The positions list below is still authoritative.</Note>}
      {unmapped.length > 0 && (
        <Note tone="warn">Not drawn on the diagram: {unmapped.map(id => <code key={id} className="mr-1">{id}</code>)}. Use the positions list.</Note>
      )}
      {source.isPending && !modelError && <Loading label="Loading BPMN…" />}
      {model && source.data && model.hasDiagram ? (
        <BpmnCanvas
          xml={source.data.bpmnXml}
          label={`BPMN diagram of ${positions.processKey} v${positions.version} with active steps at r${positions.revision}`}
          marks={marks}
          selected={selected}
          onSelect={setSelected}
          actions={
            <>
              <Button type="button" variant="outline" size="sm" aria-expanded={showList} aria-controls="instance-elements" onClick={() => setShowList(value => !value)}>
                <List aria-hidden="true" />Element list
              </Button>
              {refresh}
            </>
          }
        />
      ) : (
        <>
          {model && !model.hasDiagram && <Note tone="warn">The pinned model has no diagram interchange, so the canvas is unavailable. Its elements are listed below.</Note>}
          <div className="flex flex-wrap gap-2">{refresh}</div>
        </>
      )}
      <section aria-labelledby="active-positions" className="space-y-1">
        <h2 id="active-positions" className="text-sm font-semibold">Active at r{positions.revision}</h2>
        {positions.positions.length === 0 ? (
          <p className="text-sm">{positions.status === 'INCIDENT' ? 'No waiting positions; the incident step is frozen.' : 'No active steps.'}</p>
        ) : (
          <ol className="divide-y rounded-md border">
            {positions.positions.map((position, index) => (
              <li key={`${position.elementId}-${position.state}`} className="flex flex-wrap items-baseline gap-x-2 px-3 py-1.5 text-sm">
                <button type="button" className="text-left underline-offset-3 hover:underline" aria-pressed={selected === position.elementId}
                  onClick={() => setSelected(position.elementId)}>
                  <span className="font-semibold">{index + 1}</span> · <code>{position.elementId}</code> — {stateText[position.state] ?? position.state} ×{position.count}
                </button>
                {model && <span className="text-xs text-muted-foreground">{model.nodes.find(item => item.id === position.elementId)?.name}</span>}
              </li>
            ))}
          </ol>
        )}
        {positions.incidentElementId && (
          <p className="text-sm text-destructive">Incident at <code>{positions.incidentElementId}</code></p>
        )}
      </section>
      {selected && (
        <p className="text-sm" aria-live="polite"><span className="font-semibold">Selected:</span> {describe(node, selected)}</p>
      )}
      {model && (showList || !model.hasDiagram) && <ElementList id="instance-elements" model={model} selected={selected} onSelect={setSelected} />}
    </div>
  );
}
