import { Link } from 'react-router';
import { ArrowRight, ClipboardList, Layers, ListTree, MessageSquare, Receipt } from 'lucide-react';
import { Heading, Hint, Screen } from '@/components/app/common';

const operatorLinks = [
  { to: '/instances', label: 'Instances', text: 'Inspect, edit and retry instances', icon: ListTree },
  { to: '/definitions', label: 'Definitions', text: 'Deploy, browse versions and start', icon: Layers },
  { to: '/messages', label: 'Messages', text: 'Correlate a message', icon: MessageSquare },
  { to: '/receipts', label: 'Receipts', text: 'Check a command by ID or key', icon: Receipt },
];

// Screen 01 without sign-in: this release has no identity provider, so the
// landing page offers both journeys.
export function LandingPage() {
  return (
    <Screen crumbs={[{ label: 'Workflow' }]} role="All users">
      <div>
        <Heading>Run a workflow. See where it waits.</Heading>
        <Hint>Participants complete shared tasks; operators publish definitions, start instances, inspect execution, repair failures and send messages.</Hint>
      </div>
      <div className="grid gap-4 md:grid-cols-2">
        <section aria-labelledby="participant-title" className="rounded-lg border bg-muted/60 p-4">
          <p className="text-xs font-semibold tracking-wide text-muted-foreground uppercase">Participant</p>
          <h2 id="participant-title" className="mt-1 flex items-center gap-2 text-lg font-semibold"><ClipboardList aria-hidden="true" className="size-5" />Task inbox</h2>
          <Hint className="mt-1">Work from one shared queue of open tasks, then complete a task form.</Hint>
          <Link to="/tasks" className="mt-3 inline-flex items-center gap-1 rounded-md bg-primary px-3 py-2 text-sm font-medium text-primary-foreground no-underline hover:bg-primary/85">
            Open tasks <ArrowRight aria-hidden="true" className="size-4" />
          </Link>
        </section>
        <section aria-labelledby="operator-title" className="rounded-lg border bg-muted/60 p-4">
          <p className="text-xs font-semibold tracking-wide text-muted-foreground uppercase">Operator</p>
          <h2 id="operator-title" className="mt-1 text-lg font-semibold">Operate workflows</h2>
          <ul className="mt-2 grid gap-2 sm:grid-cols-2">
            {operatorLinks.map(item => (
              <li key={item.to}>
                <Link to={item.to} className="flex h-full items-start gap-2 rounded-md border bg-card p-2.5 no-underline hover:border-primary">
                  <item.icon aria-hidden="true" className="mt-0.5 size-4 shrink-0 text-primary" />
                  <span>
                    <span className="block text-sm font-semibold text-foreground">{item.label}</span>
                    <span className="block text-xs text-muted-foreground">{item.text}</span>
                  </span>
                </Link>
              </li>
            ))}
          </ul>
        </section>
      </div>
      <Hint>Sign-in and role checks are not part of this release; both journeys are open to everyone who can reach this server.</Hint>
    </Screen>
  );
}
