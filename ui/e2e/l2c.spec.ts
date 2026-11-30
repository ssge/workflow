// 2E accessible UI contract (wireframes w02, w04–w06, w08, w10, w12):
// "Definitions" lists a linked process key, name and current version. Version
// history has "Running instances", a row-specific "View BPMN" control, and
// "Start instance" (or "Start on current head"). Keep the "Start instance"
// dialog and "Initial variables" label from l2.spec.ts. The read-only viewer
// offers an accessible element list; the instance's "Diagram" tab has an
// accessible active positions list with BPMN IDs and states. No styling or
// marker class names are prescribed; the SVG probe checks only the diagram.
// "Open tasks": task links named by ID, "Workflow" column, "Sort" dropdown
// ("Oldest first", "Newest first", "Soonest due"), Any / Past due / Due today /
// No deadline, and a "Filters" button opening the "Filter open tasks" dialog
// with "Instance ID", "Element ID" and "Apply filters".
import { randomUUID } from 'node:crypto';
import { readFile } from 'node:fs/promises';
import { resolve } from 'node:path';
import { expect, test, type APIRequestContext, type Page } from '@playwright/test';

const fixtureKey = 'Process_Collect_from_Form';
const fixtureTask = 'Activity_1hidco5';
const originalStart = 'StartEvent_1';
const headStart = 'StartEvent_2E';
const fixtureName = 'Collect from Form';
const parallelKey = 'ParallelReview';
const root = () => resolve(test.info().config.rootDir, '../..');

type Source = {name: string; content: string};
type Result = {processKey: string; version: number; instanceId?: string};
type Receipt = {operationId: string; status: string; result?: Result; error?: unknown};

test.use({ timezoneId: 'America/New_York' });

test.beforeEach(() => {
  expect(process.env.WORKFLOW_UI_BASE_URL, 'Set WORKFLOW_UI_BASE_URL to the workflow server origin').toBeTruthy();
});

async function get<T>(request: APIRequestContext, path: string): Promise<T> {
  const response = await request.get(path);
  expect(response.status(), `GET ${path}: ${await response.text()}`).toBe(200);
  return response.json();
}

async function terminal(request: APIRequestContext, receipt: Receipt): Promise<Result> {
  expect(receipt.operationId).toBeTruthy();
  let operation!: Receipt;
  await expect.poll(async () => {
    operation = await get(request, `/v1/operations/${encodeURIComponent(receipt.operationId)}`);
    return operation.status;
  }, { timeout: 10_000 }).not.toBe('PENDING');
  expect(operation.status, JSON.stringify(operation)).toBe('SUCCEEDED');
  return operation.result!;
}

async function command(request: APIRequestContext, path: string, data: unknown): Promise<Result> {
  const response = await request.post(path, { data, headers: { 'Idempotency-Key': `l2c-ui/${randomUUID()}` } });
  expect(response.status(), `POST ${path}: ${await response.text()}`).toBe(202);
  return terminal(request, await response.json());
}

async function fixture(): Promise<Source[]> {
  return Promise.all(['flow-form.bpmn', 'form-textfield.form', 'looping_decision.dmn'].map(async name => {
    const source = await readFile(resolve(root(), 'acceptance/release1/p1-p4', name), 'utf8');
    // The shipped fixture is unnamed. Give this test deployment a name without editing it on disk.
    return { name, content: name.endsWith('.bpmn') ? source.replace(`id="${fixtureKey}"`, `id="${fixtureKey}" name="${fixtureName}"`) : source };
  }));
}

const instancePath = (id: string) => `/v1/instances/${encodeURIComponent(id)}`;

async function taskAt(request: APIRequestContext, instanceId: string, elementId: string): Promise<string> {
  const query = `/v1/tasks?instanceId=${encodeURIComponent(instanceId)}`;
  let taskId: string | undefined;
  await expect.poll(async () => {
    const { items } = await get<{items: {taskId: string; elementId: string}[]}>(request, query);
    taskId = items.find(task => task.elementId === elementId)?.taskId;
    return taskId;
  }, { timeout: 10_000, message: `open task at ${elementId} for ${instanceId}` }).toBeTruthy();
  return taskId!;
}

// Probe the painted BPMN element, not React markup. Allow either a marker on
// the BPMN element or an overlay attached to that element, without specifying
// how the app names CSS classes or colors its highlights.
function diagramGlyph(page: Page, elementId: string) {
  return page.evaluate(id => {
    const escaped = CSS.escape(id);
    const shape = document.querySelector<SVGElement>(`svg [data-element-id="${escaped}"]`);
    if (!shape || !shape.getBoundingClientRect().width) return null;
    const symbols = [shape, ...shape.querySelectorAll('rect, circle, path, polygon, text')];
    const paint = symbols.map(symbol => {
      const css = getComputedStyle(symbol);
      return [css.fill, css.stroke, css.strokeWidth, css.strokeDasharray, css.opacity];
    });
    const overlays = [...document.querySelectorAll<HTMLElement>(`[data-container-id="${escaped}"], [data-element-id="${escaped}"]`)]
      .filter(el => el instanceof HTMLElement)
      .filter(el => el.getBoundingClientRect().width && el.getBoundingClientRect().height).length;
    return { classes: [...shape.classList].sort(), paint, overlays };
  }, elementId);
}

test('catalog to exact BPMN version, start dialog and pinned active instance diagram', async ({ page, request }) => {
  const files = await fixture();
  const old = await command(request, '/v1/deployments', { files });
  const headFiles = files.map(file => ({ ...file, content: file.content.replaceAll(originalStart, headStart) }));
  const head = await command(request, '/v1/deployments', { files: headFiles });
  expect(head.version).toBe(old.version + 1);

  await page.goto('/ui/definitions');
  await expect(page.getByRole('heading', { name: 'Definitions', exact: true })).toBeVisible();
  const definition = page.getByRole('row').filter({ hasText: fixtureKey });
  await expect(definition).toContainText(fixtureName);
  await expect(definition.getByRole('cell', { name: new RegExp(`^(?:v(?:ersion)?\\s*)?${head.version}$`, 'i') })).toBeVisible();
  await definition.getByRole('link', { name: new RegExp(fixtureKey) }).click();
  await expect(page.getByRole('columnheader', { name: 'Running instances' })).toBeVisible();
  const oldVersion = page.getByRole('row').filter({ has: page.getByRole('cell', { name: new RegExp(`^v?${old.version}$`, 'i') }) });
  await expect(oldVersion.getByRole('cell', { name: '0', exact: true })).toBeVisible();
  const viewBPMN = { name: /view bpmn/i };
  await oldVersion.getByRole('link', viewBPMN).or(oldVersion.getByRole('button', viewBPMN)).click();
  await expect.poll(() => diagramGlyph(page, originalStart), { message: 'selected older version is rendered, not the head' }).not.toBeNull();
  await expect.poll(() => diagramGlyph(page, fixtureTask), { message: 'fixture task rendered in the definition canvas' }).not.toBeNull();
  const normalGlyph = await diagramGlyph(page, fixtureTask);
  const showElements = page.getByRole('button', { name: 'Element list' });
  if (await showElements.isVisible()) await showElements.click();
  await expect(page.getByRole('listitem').or(page.getByRole('option')).filter({ hasText: fixtureTask })).toBeVisible();

  await page.goBack();
  await page.getByRole('button', { name: /^(Start instance|Start on current head)$/i }).click();
  const dialog = page.getByRole('dialog', { name: /start/i });
  await dialog.getByLabel(/^Initial variables\b/i).fill('{"input":"hello"}');
  const starting = page.waitForResponse(response => response.request().method() === 'POST' && new URL(response.url()).pathname === '/v1/instances');
  await dialog.getByRole('button', { name: 'Start instance', exact: true }).click();
  const receipt = await starting;
  expect(receipt.status(), await receipt.text()).toBe(202);
  const started = await terminal(request, await receipt.json());
  expect(started).toMatchObject({ processKey: fixtureKey, version: head.version });
  expect(started.instanceId).toBeTruthy();
  const id = started.instanceId!;
  await taskAt(request, id, fixtureTask);
  const instance = await get<{variables: {input: string}; revision: number}>(request, instancePath(id));
  expect(instance.variables.input).toBe('hello');

  // Advance the head without changing the open instance pin.
  const successorFiles = headFiles.map(file => ({ ...file, content: file.content.replaceAll(fixtureTask, 'Activity_Successor') }));
  await command(request, '/v1/deployments', { files: successorFiles });
  await expect(page.getByRole('heading', { name: new RegExp(id) })).toBeVisible();
  const diagram = { name: 'Diagram', exact: true };
  await page.getByRole('tab', diagram).or(page.getByRole('link', diagram)).or(page.getByRole('button', diagram)).click();
  await expect.poll(() => diagramGlyph(page, headStart), { message: 'instance canvas renders the pinned model' }).not.toBeNull();
  const waitingForTask = /WAIT_TASK|wait(?:ing|s)?(?:\s+(?:on|for))? (?:a )?(?:user )?task/i;
  const activePosition = page.getByRole('listitem').filter({ hasText: fixtureTask }).filter({ hasText: waitingForTask });
  await expect(activePosition).toBeVisible();
  await expect(page.getByText(new RegExp(`\\br${instance.revision}\\b|\\brevision\\s+${instance.revision}\\b`, 'i')).first()).toBeVisible();
  await expect.poll(async () => {
    const current = await diagramGlyph(page, fixtureTask);
    return !!current && JSON.stringify(current) !== JSON.stringify(normalGlyph);
  }, { message: 'the open user task has a visible SVG marker or overlay' }).toBe(true);
});

function inboxQuery(page: Page, filter: (params: URLSearchParams) => boolean) {
  return page.waitForResponse(response => {
    const url = new URL(response.url());
    return response.request().method() === 'GET' && url.pathname === '/v1/tasks' && filter(url.searchParams);
  });
}

function dueControl(page: Page, name: string) {
  const options = { name, exact: true };
  return page.getByRole('button', options).or(page.getByRole('radio', options)).or(page.getByRole('tab', options));
}

test('inbox workflow names, sort and exact filters', async ({ page, request }) => {
  await command(request, '/v1/deployments', { files: [
    { name: 'parallel.bpmn', content: await readFile(resolve(root(), 'testdata/positions/parallel.bpmn'), 'utf8') },
    { name: 'empty.form', content: '{"id":"form","type":"default","schemaVersion":19,"components":[]}' },
  ] });
  const undated = (await command(request, '/v1/instances', { processKey: parallelKey })).instanceId!;
  const undatedID = await taskAt(request, undated, 'review');
  const siblingID = await taskAt(request, undated, 'aTask');
  await command(request, '/v1/deployments', { files: await fixture() });
  const dated = (await command(request, '/v1/instances', { processKey: fixtureKey, variables: { input: 'hello' } })).instanceId!;
  const datedID = await taskAt(request, dated, fixtureTask);

  // The local calendar day of the spring DST transition is 23 hours long.
  const now = new Date('2026-03-08T16:00:00Z');
  await page.clock.setFixedTime(now);
  await page.goto('/ui/tasks');
  await expect(page.getByRole('heading', { name: 'Open tasks', exact: true })).toBeVisible();
  await expect(page.getByRole('columnheader', { name: 'Workflow', exact: true })).toBeVisible();
  const taskLink = (name: string) => page.getByRole('link', { name, exact: true });
  await expect(page.getByRole('row').filter({ has: taskLink(datedID) })).toContainText(fixtureName);
  await expect(page.getByRole('row').filter({ has: taskLink(undatedID) })).toContainText(parallelKey);
  await expect(page.getByLabel('Task ID', { exact: true })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Open task', exact: true })).toBeVisible();

  const sort = page.getByRole('combobox', { name: /^Sort:?$/i });
  const sorted = inboxQuery(page, params => params.get('sort') === 'dueAsc');
  if (await sort.evaluate(control => control instanceof HTMLSelectElement)) {
    await sort.selectOption({ label: 'Soonest due' });
  } else {
    await sort.click();
    await page.getByRole('option', { name: 'Soonest due', exact: true }).click();
  }
  expect((await sorted).ok()).toBe(true);
  await expect(taskLink(datedID).or(taskLink(undatedID)).first()).toHaveAccessibleName(datedID);

  const past = inboxQuery(page, params => params.has('dueBefore'));
  await dueControl(page, 'Past due').click();
  expect(new Date(new URL((await past).url()).searchParams.get('dueBefore')!).toISOString()).toBe(now.toISOString());
  const today = inboxQuery(page, params => params.has('dueFrom'));
  await dueControl(page, 'Due today').click();
  const bounds = new URL((await today).url()).searchParams;
  expect(new Date(bounds.get('dueFrom')!).toISOString()).toBe('2026-03-08T05:00:00.000Z');
  expect(new Date(bounds.get('dueBefore')!).toISOString()).toBe('2026-03-09T04:00:00.000Z');
  const noDeadline = inboxQuery(page, params => params.get('hasDueAt') === 'false');
  await dueControl(page, 'No deadline').click();
  expect((await noDeadline).ok()).toBe(true);
  await expect(taskLink(undatedID)).toBeVisible();
  await expect(taskLink(datedID)).toHaveCount(0);
  await dueControl(page, 'Any').click();
  await expect(taskLink(datedID)).toBeVisible();

  await page.getByRole('button', { name: 'Filters', exact: true }).click();
  const filters = page.getByRole('dialog', { name: /filter/i });
  await filters.getByLabel('Instance ID', { exact: true }).fill(undated);
  await filters.getByLabel('Element ID', { exact: true }).fill('review');
  const filtered = inboxQuery(page, params => params.has('instanceId') || params.has('elementId'));
  await filters.getByRole('button', { name: 'Apply filters', exact: true }).click();
  const exact = new URL((await filtered).url()).searchParams;
  expect(exact.get('instanceId')).toBe(undated);
  expect(exact.get('elementId')).toBe('review');
  await expect(taskLink(siblingID)).toHaveCount(0);
  await expect(taskLink(datedID)).toHaveCount(0);
  await expect(taskLink(undatedID)).toBeVisible();
});

test('instances list shows start and completion times with a UTC switch', async ({ page, request }) => {
  await command(request, '/v1/deployments', { files: await fixture() });
  const start = () => command(request, '/v1/instances', { processKey: fixtureKey, variables: { input: 'hello' } });
  const completedId = (await start()).instanceId!;
  const taskId = await taskAt(request, completedId, fixtureTask);
  await command(request, `/v1/tasks/${encodeURIComponent(taskId)}/complete`, { fields: { text_command: 'terminate' } });
  type Times = { status: string; createdAt: string; endedAt: string | null };
  await expect.poll(async () => (await get<Times>(request, instancePath(completedId))).status).toBe('COMPLETED');
  const completed = await get<Times>(request, instancePath(completedId));

  const runningId = (await start()).instanceId!;
  const running = await get<Times>(request, instancePath(runningId));
  await page.goto(`/ui/instances?processKey=${fixtureKey}`);
  await expect(page.getByRole('columnheader', { name: 'Started', exact: true })).toBeVisible();
  await expect(page.getByRole('columnheader', { name: 'Completed', exact: true })).toBeVisible();
  const row = (id: string) => page.getByRole('row').filter({ has: page.getByRole('link', { name: id, exact: true }) });
  const completedRow = row(completedId);
  const runningRow = row(runningId);
  await expect(page.getByText('Times shown in America/New_York', { exact: true })).toBeVisible();
  for (const [instance, times] of [[completedRow, [completed.createdAt, completed.endedAt!]], [runningRow, [running.createdAt]]] as const) {
    await expect(instance.locator('time')).toHaveCount(times.length);
    for (const [index, time] of times.entries()) {
      const timestamp = instance.locator('time').nth(index);
      await expect(timestamp).toHaveAttribute('datetime', time);
      await expect(timestamp).not.toHaveText(time);
    }
  }
  await expect(runningRow.getByRole('cell', { name: '—', exact: true })).toBeVisible();

  const utc = page.getByRole('switch', { name: 'Show exact UTC' });
  await utc.click();
  await expect(page.getByText('Times shown in UTC', { exact: true })).toBeVisible();
  await expect(completedRow.locator('time')).toHaveText([completed.createdAt, completed.endedAt!]);
  await expect(runningRow.locator('time')).toHaveText(running.createdAt);
  await utc.click();
  await expect(page.getByText('Times shown in America/New_York', { exact: true })).toBeVisible();
  await expect(completedRow.locator('time').first()).not.toHaveText(completed.createdAt);
});
