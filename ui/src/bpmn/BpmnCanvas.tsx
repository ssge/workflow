import { useEffect, useRef, useState, type ReactNode } from 'react';
import { Maximize, Minus, Plus } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Hint, Note, Toolbar } from '@/components/app/common';

export type CanvasMark = { elementId: string; kind: 'active' | 'incident'; badge?: string };

type Element = { id: string; businessObject?: { id?: string }; parent?: unknown; labelTarget?: unknown };
type Canvas = {
  zoom(level?: number | 'fit-viewport', center?: 'auto'): number;
  addMarker(element: string, marker: string): void;
  removeMarker(element: string, marker: string): void;
  scrollToElement(element: string, padding?: number): void;
  getRootElement(): Element;
};
type Overlays = { add(element: string, type: string, overlay: { position: Record<string, number>; html: HTMLElement }): string; remove(filter: { type: string }): void };
type Registry = { get(id: string): Element | undefined };
type EventBus = { on(event: string, callback: (event: { element: Element }) => void): void };
type Viewer = { importXML(xml: string): Promise<unknown>; get(name: string): unknown; destroy(): void };

// One read-only bpmn-js viewer per mounted canvas. The immutable model is
// imported once per source; runtime marks are replaced without re-importing.
export function BpmnCanvas({ xml, label, marks = [], selected, onSelect, actions }: {
  xml: string;
  label: string;
  marks?: CanvasMark[];
  selected?: string | null;
  onSelect?: (elementId: string) => void;
  actions?: ReactNode;
}) {
  const container = useRef<HTMLDivElement>(null);
  const viewer = useRef<Viewer | null>(null);
  const [ready, setReady] = useState(false);
  const [imported, setImported] = useState<string | null>(null);
  const [failure, setFailure] = useState<string | null>(null);
  const select = useRef(onSelect);
  select.current = onSelect;
  const applied = useRef<CanvasMark[]>([]);
  const selectedMarker = useRef<string | null>(null);

  useEffect(() => {
    let disposed = false;
    let instance: Viewer | null = null;
    import('./viewer').then(({ default: NavigatedViewer }) => {
      if (disposed || !container.current) return;
      instance = new NavigatedViewer({ container: container.current }) as unknown as Viewer;
      viewer.current = instance;
      (instance.get('eventBus') as EventBus).on('element.click', event => {
        const element = event.element;
        const root = (instance!.get('canvas') as Canvas).getRootElement();
        if (element === root) return;
        const id = element.businessObject?.id ?? element.id;
        select.current?.(id);
      });
      setReady(true);
    }, error => setFailure(`The diagram viewer could not be loaded: ${error instanceof Error ? error.message : String(error)}`));
    return () => {
      disposed = true;
      instance?.destroy();
      viewer.current = null;
    };
  }, []);

  useEffect(() => {
    const current = viewer.current;
    if (!ready || !current) return;
    let cancelled = false;
    setImported(null);
    current.importXML(xml).then(() => {
      if (cancelled) return;
      (current.get('canvas') as Canvas).zoom('fit-viewport', 'auto');
      applied.current = [];
      selectedMarker.current = null;
      setFailure(null);
      setImported(xml);
    }, error => {
      if (!cancelled) setFailure(`The diagram could not be drawn: ${error instanceof Error ? error.message : String(error)}`);
    });
    return () => { cancelled = true; };
  }, [ready, xml]);

  useEffect(() => {
    const current = viewer.current;
    if (!current || imported !== xml) return;
    const canvas = current.get('canvas') as Canvas;
    const overlays = current.get('overlays') as Overlays;
    const registry = current.get('elementRegistry') as Registry;
    for (const mark of applied.current) {
      if (registry.get(mark.elementId)) canvas.removeMarker(mark.elementId, `wf-${mark.kind}`);
    }
    overlays.remove({ type: 'wf-mark' });
    const drawn = marks.filter(mark => registry.get(mark.elementId));
    for (const mark of drawn) {
      canvas.addMarker(mark.elementId, `wf-${mark.kind}`);
      if (!mark.badge) continue;
      const badge = document.createElement('span');
      badge.className = mark.kind === 'incident' ? 'wf-position-badge wf-incident-badge' : 'wf-position-badge';
      badge.textContent = mark.badge;
      badge.setAttribute('aria-hidden', 'true');
      overlays.add(mark.elementId, 'wf-mark', { position: { top: -11, right: 11 }, html: badge });
    }
    applied.current = drawn;
  }, [imported, xml, marks]);

  useEffect(() => {
    const current = viewer.current;
    if (!current || imported !== xml) return;
    const canvas = current.get('canvas') as Canvas;
    const registry = current.get('elementRegistry') as Registry;
    if (selectedMarker.current && registry.get(selectedMarker.current)) canvas.removeMarker(selectedMarker.current, 'wf-selected');
    selectedMarker.current = null;
    if (selected && registry.get(selected)) {
      canvas.addMarker(selected, 'wf-selected');
      canvas.scrollToElement(selected, 80);
      selectedMarker.current = selected;
    }
  }, [imported, xml, selected]);

  const zoom = (factor: number) => {
    const canvas = viewer.current?.get('canvas') as Canvas | undefined;
    if (canvas) canvas.zoom(canvas.zoom() * factor);
  };
  const fit = () => (viewer.current?.get('canvas') as Canvas | undefined)?.zoom('fit-viewport', 'auto');
  const usable = ready && imported === xml;

  return (
    <div className="space-y-2">
      <Toolbar>
        <Button type="button" variant="outline" size="icon-sm" aria-label="Zoom out" disabled={!usable} onClick={() => zoom(1 / 1.25)}><Minus /></Button>
        <Button type="button" variant="outline" size="icon-sm" aria-label="Zoom in" disabled={!usable} onClick={() => zoom(1.25)}><Plus /></Button>
        <Button type="button" variant="outline" size="sm" disabled={!usable} onClick={fit}><Maximize aria-hidden="true" />Fit</Button>
        {actions}
      </Toolbar>
      {failure && <Note tone="warn" role="alert">{failure}</Note>}
      <figure className="m-0">
        <div
          ref={container}
          role="group"
          aria-roledescription="diagram"
          aria-label={label}
          className="bpmn-canvas relative h-[300px] overflow-hidden rounded-md border border-border bg-white sm:h-[420px]"
        />
        <figcaption><Hint className="mt-1 text-xs">Drag to pan and scroll to zoom, or use the buttons. The element list offers the same elements by keyboard.</Hint></figcaption>
      </figure>
    </div>
  );
}
