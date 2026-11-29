import { useState, type FormEvent } from 'react';
import { Link, useNavigate, useSearchParams } from 'react-router';
import { keepPreviousData, useQuery } from '@tanstack/react-query';
import { ArrowRight, RefreshCw, SlidersHorizontal, X } from 'lucide-react';
import { listTasks, type TaskQuery, type TaskSort, type TaskStatus } from '@/lib/api';
import { localDayBounds, Time, ZoneName } from '@/lib/time';
import { ErrorNote, Heading, Hint, Ident, Loading, Pager, Screen, stackedTable, Toolbar, useMediaQuery } from '@/components/app/common';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select';
import { ToggleGroup, ToggleGroupItem } from '@/components/ui/toggle-group';
import { Dialog, DialogClose, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog';
import { Sheet, SheetClose, SheetContent, SheetDescription, SheetFooter, SheetHeader, SheetTitle } from '@/components/ui/sheet';
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table';

type Due = 'any' | 'past' | 'today' | 'none';

const sorts: [TaskSort, string][] = [['createdAsc', 'Oldest first'], ['createdDesc', 'Newest first'], ['dueAsc', 'Soonest due']];
const dues: [Due, string][] = [['any', 'Any'], ['past', 'Past due'], ['today', 'Due today'], ['none', 'No deadline']];
const statuses: TaskStatus[] = ['OPEN', 'COMPLETED', 'CANCELLED'];

function readSearch(params: URLSearchParams) {
  const sort = sorts.some(([value]) => value === params.get('sort')) ? params.get('sort') as TaskSort : 'createdAsc';
  const due = dues.some(([value]) => value === params.get('due')) ? params.get('due') as Due : 'any';
  const instanceId = params.get('instanceId') ?? '';
  const elementId = params.get('elementId') ?? '';
  // Status choices are an operator inspection scoped to one instance.
  const status = instanceId && statuses.includes(params.get('status') as TaskStatus) ? params.get('status') as TaskStatus : 'OPEN';
  return { sort, due, instanceId, elementId, status };
}

type Search = ReturnType<typeof readSearch>;

// Relative due filters become absolute UTC bounds once per search.
function dueBounds(due: Due): Pick<TaskQuery, 'dueFrom' | 'dueBefore' | 'hasDueAt'> {
  const now = new Date();
  if (due === 'past') return { dueBefore: now.toISOString() };
  if (due === 'today') {
    const { from, before } = localDayBounds(now);
    return { dueFrom: from, dueBefore: before };
  }
  if (due === 'none') return { hasDueAt: 'false' };
  return {};
}

export function TasksPage() {
  const [params, setParams] = useSearchParams();
  const search = readSearch(params);
  const update = (change: Partial<Search>) => {
    const next = { ...search, ...change };
    const query = new URLSearchParams();
    if (next.sort !== 'createdAsc') query.set('sort', next.sort);
    if (next.due !== 'any') query.set('due', next.due);
    if (next.instanceId) query.set('instanceId', next.instanceId);
    if (next.elementId) query.set('elementId', next.elementId);
    if (next.instanceId && next.status !== 'OPEN') query.set('status', next.status);
    setParams(query);
  };
  const title = search.status === 'OPEN' ? 'Open tasks' : search.status === 'COMPLETED' ? 'Completed tasks' : 'Cancelled tasks';

  return (
    <Screen crumbs={[{ label: 'Workflow', to: '/' }, { label: 'Tasks' }]} role={search.instanceId ? 'Participant · operator inspection' : 'Participant'}>
      <div>
        <Heading>{title}</Heading>
        <Hint>{search.instanceId ? 'Tasks of one instance' : 'Shared queue'} · Times shown in <ZoneName /></Hint>
      </div>
      <Controls search={search} update={update} />
      <Results key={params.toString()} search={search} onClear={() => setParams(search.sort === 'createdAsc' ? {} : { sort: search.sort })} />
      <OpenById />
    </Screen>
  );
}

function Controls({ search, update }: { search: Search; update: (change: Partial<Search>) => void }) {
  const [open, setOpen] = useState(false);
  const mobile = useMediaQuery('(max-width: 540px)');
  const active = [search.instanceId && `instance ${search.instanceId}`, search.elementId && `element ${search.elementId}`].filter(Boolean);
  return (
    <div className="space-y-3 rounded-md border bg-muted/50 p-3">
      <Toolbar className="gap-3">
        <div className="flex items-center gap-2">
          <Label htmlFor="inbox-sort">Sort:</Label>
          <NativeSelect id="inbox-sort" size="sm" value={search.sort} onChange={event => update({ sort: event.target.value as TaskSort })}>
            {sorts.map(([value, label]) => <NativeSelectOption key={value} value={value}>{label}</NativeSelectOption>)}
          </NativeSelect>
        </div>
        {search.instanceId && (
          <div className="flex items-center gap-2">
            <Label htmlFor="inbox-status">Status</Label>
            <NativeSelect id="inbox-status" size="sm" value={search.status} onChange={event => update({ status: event.target.value as TaskStatus })}>
              {statuses.map(status => <NativeSelectOption key={status} value={status}>{status}</NativeSelectOption>)}
            </NativeSelect>
          </div>
        )}
        <Button type="button" variant="outline" size="sm" className="sm:ml-auto" onClick={() => setOpen(true)}>
          <SlidersHorizontal aria-hidden="true" />Filters
        </Button>
      </Toolbar>
      <div className="flex flex-wrap items-center gap-2">
        <span id="inbox-due" className="text-sm font-medium">Due:</span>
        <ToggleGroup
          type="single"
          variant="outline"
          size="sm"
          spacing={0}
          aria-labelledby="inbox-due"
          className="flex-wrap"
          value={search.due}
          onValueChange={value => value && update({ due: value as Due })}
        >
          {dues.map(([value, label]) => (
            <ToggleGroupItem key={value} value={value} className="px-3 data-[state=on]:bg-primary data-[state=on]:text-primary-foreground">{label}</ToggleGroupItem>
          ))}
        </ToggleGroup>
      </div>
      {active.length > 0 && (
        <Toolbar>
          <span className="text-sm">Matching {active.join(' and ')}</span>
          <Button type="button" variant="ghost" size="xs" onClick={() => update({ instanceId: '', elementId: '', status: 'OPEN' })}>
            <X aria-hidden="true" />Clear
          </Button>
        </Toolbar>
      )}
      {open && (mobile
        ? <FilterSheet search={search} onApply={change => { update(change); setOpen(false); }} onClose={() => setOpen(false)} />
        : <FilterDialog search={search} onApply={change => { update(change); setOpen(false); }} onClose={() => setOpen(false)} />)}
    </div>
  );
}

type FilterProps = { search: Search; onApply: (change: Partial<Search>) => void; onClose: () => void };

function useFilterDraft(search: Search) {
  const [instanceId, setInstanceId] = useState(search.instanceId);
  const [elementId, setElementId] = useState(search.elementId);
  const fields = (
    <div className="grid gap-3">
      <div className="grid gap-1.5">
        <Label htmlFor="filter-instance">Instance ID</Label>
        <Input id="filter-instance" value={instanceId} autoComplete="off" spellCheck={false} onChange={event => setInstanceId(event.target.value)} />
      </div>
      <div className="grid gap-1.5">
        <Label htmlFor="filter-element">Element ID</Label>
        <Input id="filter-element" value={elementId} autoComplete="off" spellCheck={false} onChange={event => setElementId(event.target.value)} />
      </div>
    </div>
  );
  const values = { instanceId: instanceId.trim(), elementId: elementId.trim() };
  const clear = () => { setInstanceId(''); setElementId(''); };
  return { fields, values, clear };
}

function FilterDialog({ search, onApply, onClose }: FilterProps) {
  const draft = useFilterDraft(search);
  const submit = (event: FormEvent) => { event.preventDefault(); onApply(draft.values); };
  return (
    <Dialog open onOpenChange={open => !open && onClose()}>
      <DialogContent className="sm:max-w-md">
        <form onSubmit={submit} className="grid gap-4">
          <DialogHeader>
            <DialogTitle>Filter open tasks</DialogTitle>
            <DialogDescription>Match either or both IDs exactly.</DialogDescription>
          </DialogHeader>
          {draft.fields}
          <DialogFooter className="sm:justify-between">
            <Button type="button" variant="ghost" onClick={draft.clear}>Clear</Button>
            <div className="flex gap-2">
              <DialogClose asChild><Button type="button" variant="outline">Cancel</Button></DialogClose>
              <Button type="submit">Apply filters</Button>
            </div>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

function FilterSheet({ search, onApply, onClose }: FilterProps) {
  const draft = useFilterDraft(search);
  const submit = (event: FormEvent) => { event.preventDefault(); onApply(draft.values); };
  return (
    <Sheet open onOpenChange={open => !open && onClose()}>
      <SheetContent side="right" className="w-[88vw]">
        <form onSubmit={submit} className="flex h-full flex-col gap-4">
          <SheetHeader>
            <SheetTitle>Filter open tasks</SheetTitle>
            <SheetDescription>Match either or both IDs exactly.</SheetDescription>
          </SheetHeader>
          <div className="px-4">{draft.fields}</div>
          <SheetFooter>
            <Button type="submit">Apply filters</Button>
            <SheetClose asChild><Button type="button" variant="outline">Cancel</Button></SheetClose>
            <Button type="button" variant="ghost" onClick={draft.clear}>Clear</Button>
          </SheetFooter>
        </form>
      </SheetContent>
    </Sheet>
  );
}

// Remounted for every search, so bounds and the cursor never outlive it.
function Results({ search, onClear }: { search: Search; onClear: () => void }) {
  const [bounds, setBounds] = useState(() => ({ ...dueBounds(search.due), read: 0 }));
  const [cursors, setCursors] = useState<string[]>([]);
  const cursor = cursors[cursors.length - 1];
  const { read, ...absolute } = bounds;
  const query: TaskQuery = {
    status: search.instanceId ? search.status : undefined,
    instanceId: search.instanceId || undefined,
    elementId: search.elementId || undefined,
    sort: search.sort,
    ...absolute,
    cursor,
  };
  const tasks = useQuery({
    queryKey: ['tasks', query, read],
    queryFn: ({ signal }) => listTasks(query, signal),
    placeholderData: keepPreviousData,
  });
  const refresh = () => {
    setCursors([]);
    setBounds(current => ({ ...dueBounds(search.due), read: current.read + 1 }));
  };
  const items = tasks.data?.items ?? [];
  const filtered = search.due !== 'any' || search.instanceId || search.elementId;

  return (
    <div className="space-y-3">
      <ErrorNote error={tasks.error} stale={Boolean(tasks.data)} onRetry={() => void tasks.refetch()} />
      {tasks.isPending && <Loading />}
      {tasks.data && items.length === 0 && (
        <div className="rounded-md border border-dashed p-6 text-center">
          <p className="font-medium">{filtered ? 'No tasks match these filters.' : 'No open tasks.'}</p>
          {filtered && <Button type="button" variant="link" onClick={onClear}>Clear filters</Button>}
        </div>
      )}
      {items.length > 0 && (
        <Table className={stackedTable} aria-busy={tasks.isFetching}>
          <TableHeader>
            <TableRow>
              <TableHead>Workflow</TableHead>
              <TableHead>Task / element</TableHead>
              <TableHead>Instance · pin</TableHead>
              <TableHead>Created</TableHead>
              <TableHead>Due</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {items.map(task => (
              <TableRow key={task.taskId}>
                <TableCell data-label="Workflow" className="font-medium">{task.processName ?? task.processKey}</TableCell>
                <TableCell data-label="Task / element">
                  <div className="flex flex-col">
                    <Link className="font-semibold text-primary underline" to={`/tasks/${encodeURIComponent(task.taskId)}`}>
                      <Ident value={task.taskId} /><span aria-hidden="true"> →</span>
                    </Link>
                    <code className="text-xs text-muted-foreground">{task.elementId}</code>
                  </div>
                </TableCell>
                <TableCell data-label="Instance · pin"><Ident value={task.instanceId} className="max-w-[18ch] font-mono text-xs" /> · v{task.version}</TableCell>
                <TableCell data-label="Created"><Time value={task.createdAt} /></TableCell>
                <TableCell data-label="Due">
                  <Time value={task.dueAt} empty="No deadline" />
                  {task.status !== 'OPEN' && <span className="ml-2 text-xs text-muted-foreground">{task.status}</span>}
                </TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      )}
      <Toolbar>
        <Button type="button" variant="outline" size="sm" onClick={refresh} disabled={tasks.isFetching}>
          <RefreshCw aria-hidden="true" />Refresh
        </Button>
        {tasks.data && (
          <Pager
            hasPrevious={cursors.length > 0}
            next={tasks.data.nextCursor}
            onFirst={() => setCursors([])}
            onNext={next => setCursors(current => [...current, next])}
          />
        )}
      </Toolbar>
    </div>
  );
}

function OpenById() {
  const navigate = useNavigate();
  const [taskId, setTaskId] = useState('');
  const open = (event: FormEvent) => {
    event.preventDefault();
    const id = taskId.trim();
    if (id) navigate(`/tasks/${encodeURIComponent(id)}`);
  };
  return (
    <form onSubmit={open} className="flex flex-wrap items-end gap-2 border-t pt-4" aria-labelledby="open-by-id">
      <p id="open-by-id" className="w-full text-sm font-semibold">Open a task by ID</p>
      <div className="grid gap-1.5">
        <Label htmlFor="task-id">Task ID</Label>
        <Input id="task-id" className="w-56" value={taskId} placeholder="e.g. t-91" autoComplete="off" spellCheck={false} onChange={event => setTaskId(event.target.value)} />
      </div>
      <Button type="submit" variant="outline" disabled={!taskId.trim()}>Open task<ArrowRight aria-hidden="true" /></Button>
    </form>
  );
}
