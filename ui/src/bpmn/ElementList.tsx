import type { BpmnModel, ModelNode } from './model';
import { Hint } from '@/components/app/common';
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table';
import { cn } from '@/lib/utils';

export function describe(node: ModelNode | undefined, id: string) {
  if (!node) return id;
  return [node.name, node.kind, node.id].filter(Boolean).join(' · ');
}

// Keyboard-selectable list of the model's flow nodes, plus its sequence flows.
export function ElementList({ id, model, selected, onSelect }: {
  id?: string;
  model: BpmnModel;
  selected: string | null;
  onSelect: (elementId: string) => void;
}) {
  return (
    <div id={id} className="grid gap-4 md:grid-cols-2">
      <section aria-labelledby={`${id}-nodes`}>
        <h2 id={`${id}-nodes`} className="mb-1 text-sm font-semibold">Elements</h2>
        <ul className="divide-y rounded-md border">
          {model.nodes.map(node => (
            <li key={node.id} className={cn('flex flex-wrap items-baseline gap-x-2 px-3 py-1.5 text-sm', selected === node.id && 'bg-accent')}>
              <button type="button" className="font-medium text-primary underline-offset-3 hover:underline" aria-pressed={selected === node.id} onClick={() => onSelect(node.id)}>
                {node.name || node.id}
              </button>
              <span className="text-muted-foreground">{node.kind}</span>
              {node.name && <code className="text-xs">{node.id}</code>}
              {!node.drawn && model.hasDiagram && <span className="text-xs text-warning-foreground">not drawn</span>}
            </li>
          ))}
        </ul>
      </section>
      <section aria-labelledby={`${id}-flows`}>
        <h2 id={`${id}-flows`} className="mb-1 text-sm font-semibold">Sequence flows</h2>
        {model.flows.length === 0 ? <Hint>No sequence flows.</Hint> : (
          <Table>
            <TableHeader>
              <TableRow><TableHead>Flow</TableHead><TableHead>From</TableHead><TableHead>To</TableHead></TableRow>
            </TableHeader>
            <TableBody>
              {model.flows.map(flow => (
                <TableRow key={flow.id}>
                  <TableCell><code className="text-xs">{flow.name || flow.id}</code></TableCell>
                  <TableCell><code className="text-xs">{flow.source}</code></TableCell>
                  <TableCell><code className="text-xs">{flow.target}</code></TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        )}
      </section>
    </div>
  );
}
