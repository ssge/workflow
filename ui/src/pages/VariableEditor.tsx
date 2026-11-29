import { useState } from 'react';
import { isPlainObject, jsonText, parseExact, type Instance } from '../api';

export type Conflict = { operationId: string; currentRevision?: number; server: Instance };

// The base revision and variables are frozen when the editor opens.
export type Draft = {
  baseRevision: number;
  baseVariables: Record<string, unknown>;
  sets: { key: string; json: string }[];
  unsets: string[];
  conflict?: Conflict;
};

type Patch = { body: string; set: [string, string][]; unset: string[] };

// Builds the request text by hand so that numbers keep their exact digits.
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

function shown(variables: Record<string, unknown>, key: string) {
  return Object.prototype.hasOwnProperty.call(variables, key) ? jsonText(variables[key]) : '(absent)';
}

export function VariableEditor({ draft, busy, onChange, onClose, onSave }: {
  draft: Draft;
  busy: boolean;
  onChange: (draft: Draft) => void;
  onClose: () => void;
  onSave: (body: string) => void;
}) {
  const [problem, setProblem] = useState<string>();
  let preview: Patch | undefined;
  try {
    preview = buildPatch(draft);
  } catch {
    preview = undefined;
  }
  const save = () => {
    try {
      const patch = buildPatch(draft);
      setProblem(undefined);
      onSave(patch.body);
    } catch (error) {
      setProblem(error instanceof Error ? error.message : String(error));
    }
  };
  const updateSet = (index: number, change: Partial<{ key: string; json: string }>) =>
    onChange({ ...draft, sets: draft.sets.map((row, position) => (position === index ? { ...row, ...change } : row)) });
  const updateUnset = (index: number, value: string) =>
    onChange({ ...draft, unsets: draft.unsets.map((row, position) => (position === index ? value : row)) });
  const suffix = (index: number) => (index === 0 ? '' : ` ${index + 1}`);
  const locked = busy || Boolean(draft.conflict);

  return (
    <div className="card editor">
      <h2>Change variables <span className="muted">Base r{draft.baseRevision}</span></h2>
      <p className="muted">Patch selected root keys. All other keys stay unchanged. Values are JSON: <code>"125"</code> is a string, <code>125</code> a number, <code>null</code> a value.</p>
      <table className="edit-table">
        <thead>
          <tr><th scope="col">Key</th><th scope="col">Current JSON (r{draft.baseRevision})</th><th scope="col">New JSON</th><th scope="col"><span className="visually-hidden">Remove</span></th></tr>
        </thead>
        <tbody>
          {draft.sets.map((row, index) => (
            <tr key={`set-${index}`}>
              <td>
                <label className="visually-hidden" htmlFor={`set-key-${index}`}>{`Set key${suffix(index)}`}</label>
                <input id={`set-key-${index}`} value={row.key} disabled={locked} autoComplete="off" onChange={event => updateSet(index, { key: event.target.value })} />
              </td>
              <td><code>{row.key.trim() ? shown(draft.baseVariables, row.key.trim()) : ''}</code></td>
              <td>
                <label className="visually-hidden" htmlFor={`set-json-${index}`}>{`New JSON${suffix(index)}`}</label>
                <input id={`set-json-${index}`} className="mono" value={row.json} disabled={locked} autoComplete="off" spellCheck={false} onChange={event => updateSet(index, { json: event.target.value })} />
              </td>
              <td>
                {draft.sets.length > 1 && (
                  <button type="button" className="link" disabled={locked} onClick={() => onChange({ ...draft, sets: draft.sets.filter((_, position) => position !== index) })}>
                    Remove set row {index + 1}
                  </button>
                )}
              </td>
            </tr>
          ))}
        </tbody>
      </table>
      <div className="unsets">
        {draft.unsets.map((value, index) => (
          <div className="row" key={`unset-${index}`}>
            <label htmlFor={`unset-key-${index}`}>{`Unset key${suffix(index)}`}</label>
            <input id={`unset-key-${index}`} value={value} disabled={locked} autoComplete="off" onChange={event => updateUnset(index, event.target.value)} />
            {draft.unsets.length > 1 && (
              <button type="button" className="link" disabled={locked} onClick={() => onChange({ ...draft, unsets: draft.unsets.filter((_, position) => position !== index) })}>
                Remove unset row {index + 1}
              </button>
            )}
          </div>
        ))}
      </div>
      <div className="toolbar">
        <button type="button" disabled={locked} onClick={() => onChange({ ...draft, sets: [...draft.sets, { key: '', json: '' }] })}>Add a value to set</button>
        <button type="button" disabled={locked} onClick={() => onChange({ ...draft, unsets: [...draft.unsets, ''] })}>Add a key to remove</button>
      </div>
      <p className="muted">
        Request: <code>{preview ? `set: {${preview.set.map(([key, value]) => `${JSON.stringify(key)}: ${value}`).join(', ')}} unset: ${JSON.stringify(preview.unset)}` : 'incomplete'}</code>
      </p>
      {problem && <p className="error" role="alert">{problem}</p>}
      {draft.conflict && <ConflictView draft={draft} conflict={draft.conflict} onChange={onChange} onDiscard={onClose} />}
      <div className="toolbar">
        <button type="button" className="primary" disabled={locked} onClick={save}>Save against r{draft.baseRevision}</button>
        <button type="button" disabled={busy} onClick={onClose}>Discard draft</button>
      </div>
    </div>
  );
}

function ConflictView({ draft, conflict, onChange, onDiscard }: {
  draft: Draft;
  conflict: Conflict;
  onChange: (draft: Draft) => void;
  onDiscard: () => void;
}) {
  const server = conflict.server;
  const draftValue = new Map<string, string>();
  for (const row of draft.sets) {
    const key = row.key.trim();
    if (!key) continue;
    try {
      draftValue.set(key, jsonText(parseExact(row.json)));
    } catch {
      draftValue.set(key, row.json);
    }
  }
  for (const raw of draft.unsets) if (raw.trim()) draftValue.set(raw.trim(), '(unset)');
  const keys = [...draftValue.keys()];
  for (const key of new Set([...Object.keys(draft.baseVariables), ...Object.keys(server.variables)])) {
    if (!draftValue.has(key) && shown(draft.baseVariables, key) !== shown(server.variables, key)) keys.push(key);
  }
  const terminal = server.status === 'COMPLETED';
  const reported = conflict.currentRevision;
  return (
    <section role="region" aria-label="Edit conflict" className="conflict">
      <h3>Someone changed this instance</h3>
      <p>
        Operation {conflict.operationId} failed: REVISION_CONFLICT. No write was applied. You edited r{draft.baseRevision};
        {' '}the server now shows r{server.revision}{reported !== undefined && reported !== server.revision ? ` (reported r${reported})` : ''}.
      </p>
      <table>
        <thead>
          <tr><th scope="col">Key</th><th scope="col">Base r{draft.baseRevision}</th><th scope="col">Your draft</th><th scope="col">Server r{server.revision}</th></tr>
        </thead>
        <tbody>
          {keys.map(key => (
            <tr key={key}>
              <td>{key}</td>
              <td>{shown(draft.baseVariables, key)}</td>
              <td>{draftValue.get(key) ?? '(unchanged)'}</td>
              <td>{shown(server.variables, key)}</td>
            </tr>
          ))}
        </tbody>
      </table>
      {terminal && <p>The instance is {server.status}; the draft can no longer be saved.</p>}
      <div className="toolbar">
        <button type="button" onClick={onDiscard}>Discard</button>
        {!terminal && isPlainObject(server.variables) && (
          <button type="button" onClick={() => onChange({ ...draft, baseRevision: server.revision, baseVariables: server.variables, conflict: undefined })}>
            Review draft on r{server.revision}
          </button>
        )}
      </div>
    </section>
  );
}
