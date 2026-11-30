// 2B accessible UI contract (labels are interface, not DOM/CSS contracts):
// /ui/tasks: heading "Open tasks", task links named by ID, and a "Task ID"
// input with "Open task" button. The /ui/tasks/:id form uses the saved
// component labels (P1: "Select", "или пък команда", "Done"). Commands
// announce a receipt in a status region containing the operation ID while
// pending and the terminal state when known; show the API code on failure.
// /ui/instances: "Process key" and "Version" inputs, "Status" select, "Apply"
// button, instance links named by ID. /ui/instances/:id: heading including
// the ID, "Overview" and "History" tabs, "Edit variables" and "Retry incident"
// buttons. Edit labels: "Set key", "New JSON", optional "Unset key", and
// "Save against rN". A conflict names REVISION_CONFLICT and compares Key,
// Base, Draft and Server in an accessible table in the "Edit conflict" region.
// Retry is a "Retry incident" dialog with "Cancel" and "Retry" confirmation
// (a revision suffix on Retry is fine).
// /ui/definitions: lookup by "Process key" with "Find versions", "Deploy
// bundle" link, "Start instance" dialog with "Initial variables". Deploy uses
// the "Bundle files" picker and "Publish version" button. /ui/receipts:
// "Look up by" ("Operation ID" or "Idempotency key"), "ID or producer key",
// and "Find". /ui/messages:
// "Message name", "Correlation key", "Variables", "Send message".
import { randomUUID } from 'node:crypto';
import { readFile } from 'node:fs/promises';
import { resolve } from 'node:path';
import { expect, test, type APIRequestContext, type Page } from '@playwright/test';

type Operation = {
  operationId: string;
  status: 'PENDING' | 'SUCCEEDED' | 'FAILED';
  result?: { instanceId?: string; processKey?: string; version?: number; revision?: number };
  error?: { code: string; details?: { currentRevision?: number } };
};
type Instance = {
  instanceId: string;
  status: 'RUNNING' | 'INCIDENT' | 'COMPLETED';
  revision: number;
  version: number;
  variables: Record<string, unknown>;
  incident: { code: string; elementId: string } | null;
};
type Task = { taskId: string };

test.beforeEach(() => {
  expect(process.env.WORKFLOW_UI_BASE_URL, 'Set WORKFLOW_UI_BASE_URL to the workflow server origin').toBeTruthy();
});

const fixtureKey = 'Process_Collect_from_Form';
const instancePath = (id: string) => `/v1/instances/${encodeURIComponent(id)}`;
const operationPath = (id: string) => `/v1/operations/${encodeURIComponent(id)}`;
const taskPath = (id: string) => `/v1/tasks/${encodeURIComponent(id)}`;
const key = () => `l2-ui/${randomUUID()}`;

async function get<T>(request: APIRequestContext, path: string): Promise<T> {
  const response = await request.get(path);
  expect(response.status(), `GET ${path}: ${await response.text()}`).toBe(200);
  return response.json();
}

async function terminal(request: APIRequestContext, id: string): Promise<Operation> {
  expect(id).toBeTruthy();
  let operation!: Operation;
  await expect.poll(async () => {
    operation = await get(request, operationPath(id));
    return operation.status;
  }, { message: `operation ${id}`, timeout: 10_000 }).not.toBe('PENDING');
  expect(operation.operationId).toBe(id);
  return operation;
}

async function command(request: APIRequestContext, path: string, data: unknown, idempotencyKey = key()) {
  const response = await request.post(path, { data, headers: { 'Idempotency-Key': idempotencyKey } });
  expect(response.status(), `POST ${path}: ${await response.text()}`).toBe(202);
  const receipt: Operation = await response.json();
  const operation = await terminal(request, receipt.operationId);
  expect(operation.status, JSON.stringify(operation)).toBe('SUCCEEDED');
  return operation;
}

async function start(request: APIRequestContext, processKey: string, variables: Record<string, unknown>) {
  const operation = await command(request, '/v1/instances', { processKey, variables });
  const id = operation.result?.instanceId;
  expect(id).toBeTruthy();
  return id!;
}

async function awaitInstance(request: APIRequestContext, id: string, status: Instance['status']) {
  let instance!: Instance;
  await expect.poll(async () => {
    instance = await get(request, instancePath(id));
    return instance.status;
  }, { message: `instance ${id}`, timeout: 10_000 }).toBe(status);
  return instance;
}

async function openTask(request: APIRequestContext, instanceId: string) {
  let tasks: Task[] = [];
  await expect.poll(async () => {
    ({ items: tasks } = await get<{ items: Task[] }>(request, `/v1/tasks?status=OPEN&instanceId=${encodeURIComponent(instanceId)}`));
    return tasks.length;
  }, { message: `open task for ${instanceId}`, timeout: 10_000 }).toBe(1);
  return tasks[0].taskId;
}

function repairModel(processKey: string) {
  return `<definitions xmlns="http://www.omg.org/spec/BPMN/20100524/MODEL" xmlns:z="http://camunda.org/schema/zeebe/1.0">
  <process id="${processKey}" isExecutable="true">
    <startEvent id="begin"/>
    <scriptTask id="add"><extensionElements><z:script expression="= amount + 1" resultVariable="result"/></extensionElements></scriptTask>
    <endEvent id="end"/>
    <sequenceFlow id="one" sourceRef="begin" targetRef="add"/>
    <sequenceFlow id="two" sourceRef="add" targetRef="end"/>
  </process>
</definitions>`;
}

async function deployFixture(request: APIRequestContext) {
  const files = await Promise.all(['flow-form.bpmn', 'form-textfield.form', 'looping_decision.dmn'].map(async name => ({
    name, content: await readFile(resolve(test.info().config.rootDir, '../../acceptance/release1/p1-p4', name), 'utf8'),
  })));
  await command(request, '/v1/deployments', { files });
}

function idHeading(page: Page, id: string) {
  return page.getByRole('heading', { name: id, exact: false });
}

function awaitPost(page: Page, path: string) {
  return page.waitForResponse(response => response.request().method() === 'POST' && new URL(response.url()).pathname === path);
}

async function receiptFrom(response: Awaited<ReturnType<typeof awaitPost>>) {
  expect(response.status(), await response.text()).toBe(202);
  const receipt: Operation = await response.json();
  expect(receipt.operationId).toBeTruthy();
  return receipt;
}

async function editAmount(page: Page, value: string) {
  await page.getByRole('button', { name: 'Edit variables' }).click();
  await page.getByLabel('Set key', { exact: true }).fill('amount');
  await page.getByLabel('New JSON', { exact: true }).fill(value);
}

function p1Outcome(instance: Instance) {
  return { status: instance.status, count: instance.variables.executionCount, decision: instance.variables.decision };
}

test('L2_UI_inbox_and_P1_submission_match_API', async ({ page, request }) => {
  await deployFixture(request);
  const browserID = await start(request, fixtureKey, { input: 'hello' });
  const baselineID = await start(request, fixtureKey, { input: 'hello' });
  const taskID = await openTask(request, browserID);
  const baselineTask = await openTask(request, baselineID);

  await page.goto('/ui/tasks');
  await expect(page.getByRole('heading', { name: 'Open tasks' })).toBeVisible();
  await expect(page.getByRole('link', { name: taskID, exact: true })).toBeVisible();
  await page.getByLabel('Task ID', { exact: true }).fill(taskID);
  await page.getByRole('button', { name: 'Open task', exact: true }).click();
  await expect.poll(() => new URL(page.url()).pathname).toBe(`/ui/tasks/${encodeURIComponent(taskID)}`);
  await expect(page.getByText('Caller says: hello', { exact: true })).toBeVisible();
  await expect(page.getByText('Execution: 0', { exact: true })).toBeVisible();
  await expect(page.getByLabel('Select', { exact: true })).toHaveValue('continue');
  const field = page.getByLabel('или пък команда', { exact: true });
  await field.fill('terminate');

  // Hold browser polling until we have observed the genuine HTTP 202 receipt
  // in the UI. The real runner can finish immediately; no synthetic receipts.
  let resumePolling!: () => void;
  const pollingGate = new Promise<void>(resolve => { resumePolling = resolve; });
  await page.route('**/v1/operations/*', async route => {
    await pollingGate;
    await route.continue();
  });
  try {
    const completion = awaitPost(page, `${taskPath(taskID)}/complete`);
    await page.getByRole('button', { name: 'Done', exact: true }).click();
    const response = await completion;
    expect(response.request().postDataJSON().fields.text_command).toBe('terminate');
    const receipt = await receiptFrom(response);
    const pending = page.getByRole('status').filter({ hasText: receipt.operationId });
    await expect(pending).toContainText(/pending|submitting/i);
    await expect(field).toHaveValue('terminate');
    await expect(page.getByRole('status').filter({ hasText: /succeeded|task completed/i })).toHaveCount(0);
  } finally {
    resumePolling();
  }
  await expect(page.getByRole('status').filter({ hasText: /succeeded|task completed/i })).toBeVisible();
  const browserOutcome = p1Outcome(await awaitInstance(request, browserID, 'COMPLETED'));

  await command(request, `${taskPath(baselineTask)}/complete`, { fields: { text_command: 'terminate' } });
  const apiOutcome = p1Outcome(await awaitInstance(request, baselineID, 'COMPLETED'));
  expect(apiOutcome).toEqual({ status: 'COMPLETED', count: 1, decision: 'break' });
  expect(browserOutcome).toEqual(apiOutcome);
});

test('L2_UI_failed_task_receipt_is_not_success', async ({ page, request }) => {
  await deployFixture(request);
  const id = await start(request, fixtureKey, { input: 'hello' });
  const task = await openTask(request, id);
  await page.goto(`/ui/tasks/${encodeURIComponent(task)}`);
  const field = page.getByLabel('или пък команда', { exact: true });
  await field.fill('terminate');
  // Another client wins while this tab still has the open form.
  await command(request, `${taskPath(task)}/complete`, { fields: { text_command: 'terminate' } });
  const completion = awaitPost(page, `${taskPath(task)}/complete`);
  await page.getByRole('button', { name: 'Done', exact: true }).click();
  const receipt = await receiptFrom(await completion);
  const failed = await terminal(request, receipt.operationId);
  expect(failed.status).toBe('FAILED');
  expect(failed.error?.code).toBe('TASK_NOT_OPEN');
  await expect(page.getByText(/TASK_NOT_OPEN/)).toBeVisible();
  await expect(page.getByRole('status').filter({ hasText: /succeeded|task completed/i })).toHaveCount(0);
});

test('L2_UI_inspect_edit_API_readback_stale_draft_and_retry', async ({ page, request }) => {
  const process = `L2_Repair_${randomUUID().replace(/-/g, '_')}`;
  const deployed = await command(request, '/v1/deployments', { files: [{ name: 'repair.bpmn', content: repairModel(process) }] });
  const id = await start(request, process, { amount: '125', obsolete: true });
  const incident = await awaitInstance(request, id, 'INCIDENT');
  expect(incident.incident?.code).toBe('EVALUATION_ERROR');
  // A second instance matches key/version but not the selected status.
  const finishedID = await start(request, process, { amount: 1 });
  await awaitInstance(request, finishedID, 'COMPLETED');

  await page.goto('/ui/instances');
  await page.getByLabel('Process key', { exact: true }).fill(process);
  await page.getByLabel('Version', { exact: true }).fill(String(deployed.result!.version));
  await page.getByLabel('Status', { exact: true }).selectOption('INCIDENT');
  const filtered = page.waitForResponse(response => {
    const url = new URL(response.url());
    return response.request().method() === 'GET' && url.pathname === '/v1/instances' &&
      url.searchParams.get('processKey') === process && url.searchParams.get('version') === String(incident.version) &&
      url.searchParams.get('status') === 'INCIDENT';
  });
  await page.getByRole('button', { name: 'Apply', exact: true }).click();
  expect((await filtered).status()).toBe(200);
  const incidentLink = page.getByRole('link', { name: id, exact: true });
  await expect(incidentLink).toBeVisible();
  await expect(page.getByRole('link', { name: finishedID, exact: true })).toHaveCount(0);
  await incidentLink.click();
  await expect(idHeading(page, id)).toBeVisible();
  await expect(page.getByText('EVALUATION_ERROR', { exact: false })).toBeVisible();

  await editAmount(page, '125');
  await page.getByLabel('Unset key', { exact: true }).fill('obsolete');
  const editResponse = awaitPost(page, `${instancePath(id)}/variables`);
  await page.getByRole('button', { name: `Save against r${incident.revision}`, exact: true }).click();
  const edit = await receiptFrom(await editResponse);
  expect((await terminal(request, edit.operationId)).status).toBe('SUCCEEDED');
  const committed = await get<Instance>(request, instancePath(id));
  expect(committed.variables.amount).toBe(125); // Numeric JSON, not the original string "125".
  expect(committed.variables).not.toHaveProperty('obsolete');
  expect(committed.revision).toBe(incident.revision + 1);
  expect(committed.status).toBe('INCIDENT');

  await page.getByRole('tab', { name: 'History', exact: true }).click();
  await expect(page.getByRole('cell', { name: 'VARIABLES_EDITED', exact: true })).toBeVisible();
  await page.getByRole('tab', { name: 'Overview', exact: true }).click();
  await editAmount(page, '130');
  const apiEdit = await command(request, `${instancePath(id)}/variables`, {
    expectedRevision: committed.revision, set: { amount: 140 }, unset: [],
  });
  const serverRevision = apiEdit.result!.revision!;
  const writes: unknown[] = [];
  await page.route(`**${instancePath(id)}/variables`, async route => {
    if (route.request().method() === 'POST') writes.push(route.request().postDataJSON());
    await route.continue();
  });
  const staleResponse = awaitPost(page, `${instancePath(id)}/variables`);
  await page.getByRole('button', { name: `Save against r${committed.revision}`, exact: true }).click();
  const stale = await receiptFrom(await staleResponse);
  const failed = await terminal(request, stale.operationId);
  expect(failed.status).toBe('FAILED');
  expect(failed.error).toMatchObject({ code: 'REVISION_CONFLICT', details: { currentRevision: serverRevision } });
  const conflict = page.getByRole('region', { name: 'Edit conflict' });
  await expect(conflict).toContainText('REVISION_CONFLICT');
  await expect(conflict).toContainText(`r${committed.revision}`);
  await expect(conflict).toContainText(`r${serverRevision}`);
  const table = conflict.getByRole('table');
  for (const header of ['Key', 'Base', 'Draft', 'Server']) {
    await expect(table.getByRole('columnheader', { name: new RegExp(header, 'i') })).toBeVisible();
  }
  const comparison = table.getByRole('row').filter({ hasText: 'amount' });
  await expect(comparison.getByRole('cell')).toHaveText(['amount', '125', '130', '140']);
  expect(writes).toEqual([{ expectedRevision: committed.revision, set: { amount: 130 }, unset: [] }]);
  const afterConflict = await get<Instance>(request, instancePath(id));
  expect(afterConflict.revision).toBe(serverRevision);
  expect(afterConflict.variables.amount).toBe(140);

  const deepLink = `/ui/instances/${encodeURIComponent(id)}`;
  await page.goto(deepLink);
  await page.reload();
  await expect(idHeading(page, id)).toBeVisible();
  const retryButton = page.getByRole('button', { name: 'Retry incident' });
  const retries: unknown[] = [];
  await page.route(`**${instancePath(id)}/retry`, async route => {
    if (route.request().method() === 'POST') retries.push(route.request().postDataJSON());
    await route.continue();
  });
  await retryButton.click();
  const dialog = page.getByRole('dialog', { name: 'Retry incident' }).or(page.getByRole('alertdialog', { name: 'Retry incident' }));
  await expect(dialog).toBeVisible();
  await dialog.getByRole('button', { name: 'Cancel', exact: true }).click();
  await expect(dialog).toBeHidden();
  expect(retries).toHaveLength(0);
  await retryButton.click();
  const retryResponse = awaitPost(page, `${instancePath(id)}/retry`);
  await dialog.getByRole('button', { name: /^Retry(?: against r\d+)?$/ }).click();
  const retry = await receiptFrom(await retryResponse);
  expect(retries).toEqual([{ expectedRevision: serverRevision }]);
  expect((await terminal(request, retry.operationId)).status).toBe('SUCCEEDED');
  const completed = await awaitInstance(request, id, 'COMPLETED');
  expect(completed.incident).toBeNull();
  expect(completed.variables.result).toBe(141);
  expect(writes).toHaveLength(1);

  const unknown = await request.get('/v1/not-a-workflow-route');
  expect(unknown.status()).toBe(404);
  expect(unknown.headers()['content-type']).toContain('application/json');
  expect(await unknown.json()).toMatchObject({ error: { code: 'NOT_FOUND' } });
});

test('L2_UI_publish_start_and_recover_receipt_by_ID_or_key', async ({ page, request }) => {
  const process = `L2_Deploy_${randomUUID().replace(/-/g, '_')}`;
  await page.goto('/ui/definitions');
  await page.getByRole('link', { name: 'Deploy bundle', exact: true }).click();
  await page.getByLabel('Bundle files', { exact: true }).setInputFiles({
    name: 'repair.bpmn', mimeType: 'application/xml', buffer: Buffer.from(repairModel(process)),
  });
  const publish = awaitPost(page, '/v1/deployments');
  await page.getByRole('button', { name: 'Publish version', exact: true }).click();
  const publishResponse = await publish;
  const producerKey = publishResponse.request().headers()['idempotency-key'];
  expect(producerKey).toBeTruthy();
  const receipt = await receiptFrom(publishResponse);
  expect((await terminal(request, receipt.operationId)).result).toMatchObject({ processKey: process, version: 1 });

  await page.goto('/ui/definitions');
  await page.getByLabel('Process key', { exact: true }).fill(process);
  await page.getByRole('button', { name: 'Find versions', exact: true }).click();
  await expect(page.getByRole('cell', { name: 'CURRENT', exact: true })).toBeVisible();
  await page.getByRole('button', { name: 'Start instance', exact: true }).click();
  const dialog = page.getByRole('dialog', { name: 'Start instance' });
  await dialog.getByLabel('Initial variables', { exact: true }).fill('{"amount":6}');
  const starting = awaitPost(page, '/v1/instances');
  await dialog.getByRole('button', { name: 'Start instance', exact: true }).click();
  const started = await receiptFrom(await starting);
  const result = await terminal(request, started.operationId);
  expect(result.result).toMatchObject({ processKey: process, version: 1 });
  expect((await awaitInstance(request, result.result!.instanceId!, 'COMPLETED')).variables.result).toBe(7);

  // Seed the lookup with a key containing a slash, independently of what the
  // client's key generator happens to use.
  const lookupKey = key();
  const lookup = await command(request, '/v1/instances', { processKey: process, variables: { amount: 8 } }, lookupKey);
  for (const [label, value, path] of [
    ['Operation ID', lookup.operationId, operationPath(lookup.operationId)],
    ['Idempotency key', lookupKey, `/v1/operations/by-key/${encodeURIComponent(lookupKey)}`],
  ]) {
    await page.goto('/ui/receipts');
    await page.getByLabel('Look up by', { exact: true }).selectOption({ label });
    await page.getByLabel('ID or producer key', { exact: true }).fill(value);
    const queried = page.waitForResponse(response => response.request().method() === 'GET' && new URL(response.url()).pathname === path);
    await page.getByRole('button', { name: 'Find', exact: true }).click();
    expect((await queried).status()).toBe(200);
    const shown = page.getByRole('status').filter({ hasText: lookup.operationId });
    await expect(shown).toContainText(/succeeded/i);
  }
});

test('L2_UI_message_uses_public_route_even_before_2D', async ({ page }) => {
  await page.goto('/ui/messages');
  await page.getByLabel('Message name', { exact: true }).fill('PaymentReceived');
  const correlationKey = `order-${randomUUID()}`;
  await page.getByLabel('Correlation key', { exact: true }).fill(correlationKey);
  await page.getByLabel('Variables', { exact: true }).fill('{"paymentRef":"P-593"}');
  const sent = awaitPost(page, '/v1/messages');
  await page.getByRole('button', { name: 'Send message', exact: true }).click();
  const response = await sent; // 2D owns the response semantics; do not mock them.
  expect(response.request().headers()['idempotency-key']).toBeTruthy();
  expect(response.request().postDataJSON()).toEqual({
    messageName: 'PaymentReceived', correlationKey, variables: { paymentRef: 'P-593' },
  });
});
