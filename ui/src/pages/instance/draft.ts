import { jsonText, parseExact, type Instance } from '@/lib/api';

export type Conflict = { operationId: string; currentRevision?: number; server: Instance };

// The base revision and variables are frozen when the editor opens.
export type Draft = {
  baseRevision: number;
  baseVariables: Record<string, unknown>;
  sets: { key: string; json: string }[];
  unsets: string[];
  conflict?: Conflict;
};

export type Patch = { body: string; set: [string, string][]; unset: string[] };

// Builds the request text by hand so that numbers keep their exact digits.
// Blank rows are ignored.
export function buildPatch(draft: Draft): Patch {
  const set: [string, string][] = [];
  const seen = new Set<string>();
  draft.sets.forEach((row, index) => {
    const key = row.key.trim();
    const json = row.json.trim();
    if (!key && !json) return;
    const label = draft.sets.length > 1 ? ` (row ${index + 1})` : '';
    if (!key) throw new Error(`Set key is empty${label}`);
    if (!json) throw new Error(`New JSON for "${key}" is empty`);
    if (seen.has(key)) throw new Error(`"${key}" is set twice`);
    let value: unknown;
    try {
      value = parseExact(json);
    } catch (error) {
      throw new Error(`New JSON for "${key}" is not valid JSON: ${error instanceof Error ? error.message : String(error)}`);
    }
    seen.add(key);
    set.push([key, jsonText(value)]);
  });
  const unset: string[] = [];
  for (const raw of draft.unsets) {
    const key = raw.trim();
    if (!key) continue;
    if (seen.has(key)) throw new Error(`"${key}" cannot be both set and unset`);
    if (unset.includes(key)) throw new Error(`"${key}" is unset twice`);
    unset.push(key);
  }
  if (set.length === 0 && unset.length === 0) throw new Error('The patch is empty: set or unset at least one key');
  const setText = set.map(([key, value]) => `${JSON.stringify(key)}:${value}`).join(',');
  return {
    body: `{"expectedRevision":${draft.baseRevision},"set":{${setText}},"unset":${JSON.stringify(unset)}}`,
    set,
    unset,
  };
}

export function shown(variables: Record<string, unknown>, key: string) {
  return Object.prototype.hasOwnProperty.call(variables, key) ? jsonText(variables[key]) : '(absent)';
}
