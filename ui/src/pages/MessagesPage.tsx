import { useState, type FormEvent } from 'react';
import { Link } from 'react-router';
import { Send } from 'lucide-react';
import { apiPath, objectText } from '@/lib/api';
import { useCommand } from '@/lib/command';
import { Heading, Hint, Note, Receipt, Screen, Toolbar } from '@/components/app/common';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import { Textarea } from '@/components/ui/textarea';

// Screen 16. The correlation key identifies a wait; the idempotency key
// identifies this send.
export function MessagesPage() {
  const [messageName, setMessageName] = useState('');
  const [correlationKey, setCorrelationKey] = useState('');
  const [variables, setVariables] = useState('');
  const [problem, setProblem] = useState<string>();
  const command = useCommand('message');

  const send = (event: FormEvent) => {
    event.preventDefault();
    let text: string | undefined;
    try {
      text = objectText(variables, 'Variables');
    } catch (error) {
      setProblem(error instanceof Error ? error.message : String(error));
      return;
    }
    if (!messageName.trim() || !correlationKey) {
      setProblem('Message name and correlation key are required');
      return;
    }
    setProblem(undefined);
    const body = `{"messageName":${JSON.stringify(messageName.trim())},"correlationKey":${JSON.stringify(correlationKey)},"variables":${text ?? '{}'}}`;
    void command.submit(apiPath('messages'), body);
  };

  return (
    <Screen crumbs={[{ label: 'Workflow', to: '/' }, { label: 'Messages' }]} role="Operator">
      <Heading>Send message</Heading>
      <form className="max-w-xl space-y-4" onSubmit={send}>
        <div className="grid gap-1.5">
          <Label htmlFor="message-name">Message name</Label>
          <Input id="message-name" value={messageName} onChange={event => setMessageName(event.target.value)} autoComplete="off" disabled={command.busy} />
        </div>
        <div className="grid gap-1.5">
          <Label htmlFor="message-key">Correlation key</Label>
          <Input id="message-key" value={correlationKey} onChange={event => setCorrelationKey(event.target.value)} autoComplete="off" disabled={command.busy} />
        </div>
        <div className="grid gap-1.5">
          <div className="flex items-baseline gap-1.5">
            <Label htmlFor="message-variables">Variables</Label>
            <span className="text-sm text-muted-foreground" aria-hidden="true">· JSON object</span>
          </div>
          <Textarea id="message-variables" className="font-mono" rows={4} value={variables} placeholder='{"paymentRef": "P-593"}' spellCheck={false}
            aria-describedby="message-variables-help" onChange={event => setVariables(event.target.value)} disabled={command.busy} />
          <Hint id="message-variables-help">
            JSON object merged into the root variables of the matching instance; blank means {'{}'}. Consumes a matching wait. No match is buffered.
          </Hint>
        </div>
        {problem && <Note tone="error" role="alert">{problem}</Note>}
        <Toolbar>
          <Button type="submit" disabled={command.busy}><Send aria-hidden="true" />Send message</Button>
        </Toolbar>
      </form>
      <Receipt state={command.state} onResume={command.resume} onRetry={command.retry} success={operation => {
        const result = operation.result as { instanceId?: string; revision?: number } | undefined;
        return result?.instanceId
          ? <p>Correlated with <Link className="underline" to={`/instances/${encodeURIComponent(result.instanceId)}`}>{result.instanceId}</Link> at r{result.revision}.</p>
          : null;
      }} />
    </Screen>
  );
}
