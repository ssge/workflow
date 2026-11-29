import { BrowserRouter, Link, Navigate, NavLink, Route, Routes, useSearchParams } from 'react-router';
import { cn } from '@/lib/utils';
import { UTCProvider } from '@/lib/time';
import { Screen, Heading } from '@/components/app/common';
import { LandingPage } from '@/pages/LandingPage';
import { TasksPage } from '@/pages/TasksPage';
import { TaskPage } from '@/pages/TaskPage';
import { DefinitionsPage } from '@/pages/DefinitionsPage';
import { VersionsPage } from '@/pages/VersionsPage';
import { DefinitionBpmnPage } from '@/pages/DefinitionBpmnPage';
import { DeployPage } from '@/pages/DeployPage';
import { InstancesPage } from '@/pages/InstancesPage';
import { InstanceLayout, InstanceOverview } from '@/pages/instance/InstanceLayout';
import { InstanceHistory } from '@/pages/instance/InstanceHistory';
import { InstanceDiagram } from '@/pages/instance/InstanceDiagram';
import { InstanceEdit } from '@/pages/instance/InstanceEdit';
import { MessagesPage } from '@/pages/MessagesPage';
import { ReceiptsPage } from '@/pages/ReceiptsPage';

const participant = [['/tasks', 'Tasks']] as const;
const operator = [
  ['/instances', 'Instances'],
  ['/definitions', 'Definitions'],
  ['/messages', 'Messages'],
  ['/receipts', 'Receipts'],
] as const;

function NavItem({ to, label }: { to: string; label: string }) {
  return (
    <NavLink
      to={to}
      className={({ isActive }) => cn(
        'rounded-md px-2.5 py-1.5 text-sm font-medium text-bar-foreground hover:bg-muted hover:text-foreground',
        isActive && 'bg-primary text-primary-foreground hover:bg-primary hover:text-primary-foreground',
      )}
    >
      {label}
    </NavLink>
  );
}

export function App() {
  return (
    <BrowserRouter basename="/ui">
      <UTCProvider>
        <a className="sr-only focus:not-sr-only focus:absolute focus:top-2 focus:left-2 focus:z-50 focus:rounded focus:bg-card focus:px-3 focus:py-2" href="#main">Skip to content</a>
        <header className="border-b border-border bg-card">
          <div className="mx-auto flex max-w-6xl flex-wrap items-center gap-x-4 gap-y-2 px-3 py-2 sm:px-5">
            <Link to="/" className="mr-2 flex items-center gap-2 text-base font-bold text-foreground no-underline">
              <span aria-hidden="true" className="grid size-6 place-items-center rounded bg-primary text-xs text-primary-foreground">W</span>
              Workflow
            </Link>
            <nav aria-label="Sections" className="flex flex-wrap items-center gap-1">
              {participant.map(([to, label]) => <NavItem key={to} to={to} label={label} />)}
              <span aria-hidden="true" className="mx-1 h-5 w-px bg-border" />
              {operator.map(([to, label]) => <NavItem key={to} to={to} label={label} />)}
            </nav>
          </div>
        </header>
        <main id="main" className="mx-auto max-w-6xl px-3 py-4 sm:px-5 sm:py-6">
          <Routes>
            <Route index element={<LandingPage />} />
            <Route path="tasks" element={<TasksPage />} />
            <Route path="tasks/:taskId" element={<TaskPage />} />
            <Route path="definitions" element={<DefinitionsRoute />} />
            <Route path="definitions/deploy" element={<DeployPage />} />
            <Route path="definitions/:processKey" element={<VersionsPage />} />
            <Route path="definitions/:processKey/versions/:version/bpmn" element={<DefinitionBpmnPage />} />
            <Route path="instances" element={<InstancesPage />} />
            <Route path="instances/:instanceId" element={<InstanceLayout />}>
              <Route index element={<InstanceOverview />} />
              <Route path="history" element={<InstanceHistory />} />
              <Route path="diagram" element={<InstanceDiagram />} />
              <Route path="edit" element={<InstanceEdit />} />
            </Route>
            <Route path="messages" element={<MessagesPage />} />
            <Route path="receipts" element={<ReceiptsPage />} />
            <Route path="*" element={<NotFound />} />
          </Routes>
        </main>
      </UTCProvider>
    </BrowserRouter>
  );
}

// Older links used ?processKey= on the catalog for version history.
function DefinitionsRoute() {
  const [params] = useSearchParams();
  const key = params.get('processKey');
  return key ? <Navigate to={`/definitions/${encodeURIComponent(key)}`} replace /> : <DefinitionsPage />;
}

function NotFound() {
  return (
    <Screen crumbs={[{ label: 'Workflow', to: '/' }, { label: 'Not found' }]} role="All users">
      <Heading>Page not found</Heading>
      <p>There is no screen at this address. <Link className="text-primary underline" to="/">Go to the start page</Link>.</p>
    </Screen>
  );
}
