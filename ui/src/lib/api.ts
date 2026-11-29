import { parse as parseLossless, stringify as stringifyLossless } from 'lossless-json';

// Thin client for the public /v1 HTTP API. The UI has no other backend.

export type ErrorObject = { code: string; message: string; details?: Record<string, unknown> };

export type Operation = {
  operationId: string;
  status: 'PENDING' | 'SUCCEEDED' | 'FAILED';
  result?: Record<string, unknown>;
  error?: ErrorObject;
};

export type Page<T> = { items: T[]; nextCursor: string | null };

export class ApiError extends Error {
  constructor(public status: number, public error: ErrorObject) {
    super(`${error.code}: ${error.message}`);
  }
}

// The request may or may not have been admitted; retry with the same key.
export class UnconfirmedError extends Error {
  constructor(public key: string, cause: unknown) {
    super(`Outcome not confirmed: ${cause instanceof Error ? cause.message : String(cause)}`);
  }
}

export function apiPath(...segments: string[]): string {
  return '/v1/' + segments.map(encodeURIComponent).join('/');
}

export function withQuery(path: string, params: Record<string, string | undefined>): string {
  const query = new URLSearchParams();
  for (const [name, value] of Object.entries(params)) {
    if (value !== undefined && value !== '') query.set(name, value);
  }
  const text = query.toString();
  return text ? `${path}?${text}` : path;
}

async function errorFrom(response: Response): Promise<ApiError> {
  const text = await response.text();
  try {
    const body = JSON.parse(text) as { error?: ErrorObject };
    if (body.error && typeof body.error.code === 'string') return new ApiError(response.status, body.error);
  } catch {
    // Not an error envelope.
  }
  return new ApiError(response.status, { code: `HTTP_${response.status}`, message: text.slice(0, 200) || response.statusText });
}

export async function getText(path: string, signal?: AbortSignal): Promise<string> {
  const response = await fetch(path, { headers: { Accept: 'application/json' }, signal, cache: 'no-store' });
  if (response.status !== 200) throw await errorFrom(response);
  return response.text();
}

export async function getJSON<T>(path: string, signal?: AbortSignal): Promise<T> {
  return JSON.parse(await getText(path, signal)) as T;
}

export function newKey(prefix: string): string {
  return `ui-${prefix}-${crypto.randomUUID()}`;
}

const sleep = (ms: number, signal?: AbortSignal) => new Promise<void>((resolve, reject) => {
  const timer = setTimeout(resolve, ms);
  signal?.addEventListener('abort', () => { clearTimeout(timer); reject(signal.reason); }, { once: true });
});

// Admit a command: POST the exact body text with the given idempotency key.
// Transport failures and 503 are retried with the same key; a definite HTTP
// rejection throws ApiError. Returns the 202 receipt, which is not success.
export async function admit(path: string, body: string, key: string, signal?: AbortSignal): Promise<Operation> {
  let last: unknown;
  for (let attempt = 0; attempt < 3; attempt++) {
    if (attempt > 0) await sleep(300 * attempt, signal);
    let response: Response;
    try {
      response = await fetch(path, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json', Accept: 'application/json', 'Idempotency-Key': key },
        body,
        signal,
      });
    } catch (error) {
      if (signal?.aborted) throw error;
      last = error;
      continue;
    }
    if (response.status === 202) return (await response.json()) as Operation;
    const error = await errorFrom(response);
    if (response.status !== 503) throw error;
    last = error;
  }
  throw new UnconfirmedError(key, last);
}

export function operationPath(id: string) {
  return apiPath('operations', id);
}

export function operationByKeyPath(key: string) {
  return apiPath('operations', 'by-key', key);
}

// Poll an operation until it is terminal, with capped exponential backoff.
// Transient read failures keep polling until the deadline.
export async function waitForOperation(id: string, signal: AbortSignal, timeoutMs = 120_000): Promise<Operation> {
  const deadline = Date.now() + timeoutMs;
  let delay = 200;
  let last: unknown;
  for (;;) {
    try {
      const operation = await getJSON<Operation>(operationPath(id), signal);
      if (operation.status !== 'PENDING') return operation;
    } catch (error) {
      if (signal.aborted) throw error;
      if (error instanceof ApiError && error.status !== 503) throw error;
      last = error;
    }
    if (Date.now() + delay > deadline) throw new UnconfirmedError('', last ?? new Error('still pending'));
    await sleep(delay, signal);
    delay = Math.min(delay * 2, 2000);
  }
}

// Instance representation with variables kept lossless (LosslessNumber).
export type Instance = {
  instanceId: string;
  processKey: string;
  version: number;
  status: 'RUNNING' | 'INCIDENT' | 'COMPLETED';
  revision: number;
  variables: Record<string, unknown>;
  createdAt: string;
  endedAt: string | null;
  incident: { code: string; elementId: string; message: string } | null;
};

export async function getInstance(id: string, signal?: AbortSignal): Promise<Instance> {
  const text = await getText(apiPath('instances', id), signal);
  const meta = JSON.parse(text) as Instance;
  const exact = parseLossless(text) as { variables?: Record<string, unknown> };
  return { ...meta, variables: exact.variables ?? {} };
}

// Exact JSON text for a value parsed losslessly.
export function jsonText(value: unknown, indent?: number): string {
  return stringifyLossless(value, undefined, indent) ?? 'undefined';
}

// Parse user-entered JSON without losing numeric precision. Throws on
// invalid JSON or duplicate keys.
export function parseExact(text: string): unknown {
  return parseLossless(text);
}

export function isPlainObject(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value) && value.constructor === Object;
}

// Validates an optional JSON object text and returns it normalized (exact
// numbers) or undefined when blank.
export function objectText(text: string, what: string): string | undefined {
  if (text.trim() === '') return undefined;
  let value: unknown;
  try {
    value = parseExact(text);
  } catch (error) {
    throw new Error(`${what} is not valid JSON: ${error instanceof Error ? error.message : String(error)}`);
  }
  if (!isPlainObject(value)) throw new Error(`${what} must be a JSON object`);
  return jsonText(value);
}

export async function getOperation(id: string, signal?: AbortSignal): Promise<Operation> {
  return getJSON<Operation>(operationPath(id), signal);
}

export type TaskStatus = 'OPEN' | 'COMPLETED' | 'CANCELLED';

export type TaskSummary = {
  taskId: string;
  instanceId: string;
  elementId: string;
  processKey: string;
  processName: string | null;
  version: number;
  status: TaskStatus;
  createdAt: string;
  dueAt: string | null;
};

export type FormComponent = {
  type: string;
  id?: string;
  key?: string;
  label?: string;
  text?: string;
  value?: string | null;
  values?: { label: string; value: string }[];
  action?: string;
  layout?: { row?: string; columns?: number | null };
};

export type TaskView = TaskSummary & {
  formId: string;
  components: FormComponent[];
  closedAt: string | null;
  reason: string | null;
};

export type TaskSort = 'createdAsc' | 'createdDesc' | 'dueAsc';

export type TaskQuery = {
  status?: TaskStatus;
  instanceId?: string;
  elementId?: string;
  sort?: TaskSort;
  dueFrom?: string;
  dueBefore?: string;
  hasDueAt?: 'true' | 'false';
  cursor?: string;
};

export function listTasks(query: TaskQuery, signal?: AbortSignal) {
  return getJSON<Page<TaskSummary>>(withQuery(apiPath('tasks'), { ...query, sort: query.sort === 'createdAsc' ? undefined : query.sort }), signal);
}

export function getTask(id: string, signal?: AbortSignal) {
  return getJSON<TaskView>(apiPath('tasks', id), signal);
}

export type DefinitionHead = {
  processKey: string;
  processName: string | null;
  currentVersion: number;
  publishedAt: string;
};

export type DefinitionVersion = {
  processKey: string;
  version: number;
  label: string;
  createdAt: string;
  runningInstanceCount: number;
};

export type BpmnSource = { processKey: string; version: number; fileName: string; bpmnXml: string };

export function listDefinitions(cursor: string | undefined, signal?: AbortSignal) {
  return getJSON<Page<DefinitionHead>>(withQuery(apiPath('definitions'), { cursor }), signal);
}

export function listVersions(processKey: string, cursor: string | undefined, signal?: AbortSignal) {
  return getJSON<Page<DefinitionVersion>>(withQuery(apiPath('definitions', processKey, 'versions'), { cursor }), signal);
}

export function getBpmn(processKey: string, version: number, signal?: AbortSignal) {
  return getJSON<BpmnSource>(apiPath('definitions', processKey, 'versions', String(version), 'bpmn'), signal);
}

export type InstanceStatus = Instance['status'];

export type InstanceSummary = {
  instanceId: string;
  processKey: string;
  version: number;
  status: InstanceStatus;
  revision: number;
  createdAt: string;
  endedAt: string | null;
};

export type InstanceFilter = { processKey?: string; version?: string; status?: string; cursor?: string };

export function listInstances(filter: InstanceFilter, signal?: AbortSignal) {
  return getJSON<Page<InstanceSummary>>(withQuery(apiPath('instances'), filter), signal);
}

export type HistoryEntry = {
  instanceId: string;
  revision: number;
  kind: string;
  elementId?: string;
  at: string;
  fromVersion?: number;
  toVersion?: number;
};

export function listHistory(instanceId: string, cursor: string | undefined, signal?: AbortSignal) {
  return getJSON<Page<HistoryEntry>>(withQuery(apiPath('instances', instanceId, 'history'), { cursor }), signal);
}

export type PositionState = 'WAIT_TASK' | 'WAIT_MESSAGE' | 'WAIT_JOIN' | 'READY';

export type Positions = {
  instanceId: string;
  processKey: string;
  version: number;
  revision: number;
  status: InstanceStatus;
  incidentElementId: string | null;
  positions: { elementId: string; state: PositionState; count: number }[];
};

export function getPositions(instanceId: string, signal?: AbortSignal) {
  return getJSON<Positions>(apiPath('instances', instanceId, 'positions'), signal);
}

export function errorText(error: unknown): string {
  if (error instanceof ApiError) return `${error.error.code}: ${error.error.message}`;
  return error instanceof Error ? error.message : String(error);
}
