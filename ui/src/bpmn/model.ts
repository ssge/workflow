// A text model of a BPMN source for the accessible element list. It reads the
// same XML as the canvas without evaluating or rendering any of its content.

const modelNS = 'http://www.omg.org/spec/BPMN/20100524/MODEL';
const diNS = 'http://www.omg.org/spec/BPMN/20100524/DI';

export type ModelNode = { id: string; name: string | null; type: string; kind: string; attachedTo: string | null; drawn: boolean };
export type ModelFlow = { id: string; name: string | null; source: string; target: string };
export type BpmnModel = { processName: string | null; nodes: ModelNode[]; flows: ModelFlow[]; hasDiagram: boolean };

const ignored = new Set(['sequenceFlow', 'dataObject', 'dataObjectReference', 'dataStoreReference', 'textAnnotation', 'association', 'group', 'laneSet']);

function words(type: string) {
  return type.replace(/([a-z])([A-Z])/g, '$1 $2').toLowerCase();
}

function children(parent: Element) {
  return [...parent.children].filter(child => child.namespaceURI === modelNS);
}

export function parseBpmn(xml: string): BpmnModel {
  const document = new DOMParser().parseFromString(xml, 'application/xml');
  if (document.getElementsByTagName('parsererror').length > 0) throw new Error('The BPMN source is not well-formed XML');
  const drawn = new Set([...document.getElementsByTagNameNS(diNS, 'BPMNShape')].map(shape => shape.getAttribute('bpmnElement') ?? ''));
  const processes = [...document.getElementsByTagNameNS(modelNS, 'process')];
  const nodes: ModelNode[] = [];
  const flows: ModelFlow[] = [];
  const visit = (container: Element) => {
    for (const element of children(container)) {
      const id = element.getAttribute('id');
      const type = element.localName;
      if (!id) continue;
      if (type === 'sequenceFlow') {
        flows.push({ id, name: element.getAttribute('name'), source: element.getAttribute('sourceRef') ?? '', target: element.getAttribute('targetRef') ?? '' });
        continue;
      }
      if (ignored.has(type)) continue;
      nodes.push({ id, name: element.getAttribute('name'), type, kind: words(type), attachedTo: element.getAttribute('attachedToRef'), drawn: drawn.has(id) });
      if (type === 'subProcess' || type === 'transaction' || type === 'adHocSubProcess') visit(element);
    }
  };
  processes.forEach(visit);
  return { processName: processes[0]?.getAttribute('name')?.trim() || null, nodes, flows, hasDiagram: drawn.size > 0 };
}
