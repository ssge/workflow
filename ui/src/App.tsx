import { BrowserRouter, Link, Navigate, NavLink, Route, Routes } from 'react-router';
import { UTCProvider, UTCToggle } from './components';
import { DefinitionsPage } from './pages/DefinitionsPage';
import { DeployPage } from './pages/DeployPage';
import { InstancePage } from './pages/InstancePage';
import { InstancesPage } from './pages/InstancesPage';
import { MessagesPage } from './pages/MessagesPage';
import { ReceiptsPage } from './pages/ReceiptsPage';
import { TaskPage } from './pages/TaskPage';
import { TasksPage } from './pages/TasksPage';

const sections = [
  ['/tasks', 'Tasks'],
  ['/instances', 'Instances'],
  ['/definitions', 'Definitions'],
  ['/receipts', 'Receipts'],
  ['/messages', 'Messages'],
] as const;

export function App() {
  return (
    <BrowserRouter basename="/ui">
      <UTCProvider>
        <a className="skip" href="#main">Skip to content</a>
        <header className="top">
          <Link to="/tasks" className="brand">Workflow</Link>
          <nav aria-label="Sections">
            {sections.map(([to, label]) => <NavLink key={to} to={to}>{label}</NavLink>)}
          </nav>
          <UTCToggle />
        </header>
        <main id="main">
          <Routes>
            <Route index element={<Navigate to="/tasks" replace />} />
            <Route path="tasks" element={<TasksPage />} />
            <Route path="tasks/:taskId" element={<TaskPage />} />
            <Route path="instances" element={<InstancesPage />} />
            <Route path="instances/:instanceId" element={<InstancePage />} />
            <Route path="definitions" element={<DefinitionsPage />} />
            <Route path="definitions/deploy" element={<DeployPage />} />
            <Route path="receipts" element={<ReceiptsPage />} />
            <Route path="messages" element={<MessagesPage />} />
            <Route path="*" element={<NotFound />} />
          </Routes>
        </main>
      </UTCProvider>
    </BrowserRouter>
  );
}

function NotFound() {
  return (
    <section>
      <h1>Page not found</h1>
      <p><Link to="/tasks">Go to open tasks</Link></p>
    </section>
  );
}
