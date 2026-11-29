import { useMemo, useState } from 'react';
import { Link, useParams } from 'react-router';
import { useQuery } from '@tanstack/react-query';
import { List } from 'lucide-react';
import { getBpmn } from '@/lib/api';
import { cn } from '@/lib/utils';
import { parseBpmn, type BpmnModel } from '@/bpmn/model';
import { BpmnCanvas } from '@/bpmn/BpmnCanvas';
import { describe, ElementList } from '@/bpmn/ElementList';
import { ErrorNote, Heading, Hint, Loading, Note, Screen } from '@/components/app/common';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { bpmnPath, versionsPath } from './DefinitionsPage';
import { useVersions } from './VersionsPage';

export function useBpmn(processKey: string | undefined, version: number | undefined) {
  return useQuery({
    queryKey: ['bpmn', processKey, version],
    queryFn: ({ signal }) => getBpmn(processKey!, version!, signal),
    enabled: Boolean(processKey) && version !== undefined && Number.isInteger(version),
    // A published version's source is immutable.
    staleTime: Infinity,
  });
}

export function useModel(xml: string | undefined): { model?: BpmnModel; error?: string } {
  return useMemo(() => {
    if (xml === undefined) return {};
    try {
      return { model: parseBpmn(xml) };
    } catch (error) {
      return { error: error instanceof Error ? error.message : String(error) };
    }
  }, [xml]);
}

// Screen 06: the immutable BPMN of one exact version; a model, not live state.
export function DefinitionBpmnPage() {
  const { processKey = '', version: versionText = '' } = useParams();
  const version = Number(versionText);
  const source = useBpmn(processKey, version);
  const versions = useVersions(processKey);
  const { model, error: modelError } = useModel(source.data?.bpmnXml);
  const [selected, setSelected] = useState<string | null>(null);
  const [showList, setShowList] = useState(false);
  const node = model?.nodes.find(item => item.id === selected);
  const listVisible = showList || (model && !model.hasDiagram);

  return (
    <Screen crumbs={[{ label: 'Definitions', to: '/definitions' }, { label: processKey, to: versionsPath(processKey) }, { label: 'BPMN' }]} role="Read only">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
        <Heading>{processKey} · v{versionText}</Heading>
        <Badge variant="secondary" className="rounded-sm">Definition</Badge>
        {versions.data && versions.data.length > 1 && (
          <nav aria-label="Versions" className="flex flex-wrap overflow-hidden rounded-md border">
            {versions.data.map(item => (
              <Link
                key={item.version}
                to={bpmnPath(processKey, item.version)}
                aria-current={item.version === version ? 'page' : undefined}
                className={cn('border-l px-2.5 py-1 text-sm no-underline first:border-l-0 hover:bg-muted',
                  item.version === version && 'bg-primary text-primary-foreground hover:bg-primary')}
              >
                v{item.version}
              </Link>
            ))}
          </nav>
        )}
      </div>
      {model?.processName && <Hint>{model.processName} · {source.data?.fileName}</Hint>}
      <ErrorNote error={source.error} onRetry={() => void source.refetch()} />
      {source.isPending && <Loading label="Loading BPMN…" />}
      {modelError && <Note tone="error" role="alert">{modelError}</Note>}
      {model && source.data && (
        <>
          {model.hasDiagram ? (
            <BpmnCanvas
              xml={source.data.bpmnXml}
              label={`BPMN diagram of ${processKey} v${versionText}`}
              selected={selected}
              onSelect={setSelected}
              actions={
                <Button type="button" variant="outline" size="sm" aria-expanded={showList} aria-controls="definition-elements" onClick={() => setShowList(value => !value)}>
                  <List aria-hidden="true" />Element list
                </Button>
              }
            />
          ) : (
            <Note tone="warn">This BPMN file has no diagram interchange (shape positions), so the canvas is unavailable. Its elements and flows are listed below.</Note>
          )}
          <p className="text-sm" aria-live="polite">
            <span className="font-semibold">Selected:</span> {selected ? describe(node, selected) : 'nothing — choose an element on the canvas or in the element list'}
          </p>
          {listVisible && <ElementList id="definition-elements" model={model} selected={selected} onSelect={setSelected} />}
        </>
      )}
    </Screen>
  );
}
