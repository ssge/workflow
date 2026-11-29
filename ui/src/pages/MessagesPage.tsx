import { useState, type FormEvent } from 'react';
import { Link } from 'react-router';
import { apiPath, objectText } from '../api';
import { useCommand } from '../command';
import { Receipt } from '../components';

// Correlates one message through the public route. The correlation key
// identifies the wait; the idempotency key identifies this send.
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
    <section>
      <h1>Send message</h1>
      <form className="card stack" onSubmit={send}>
        <div className="field">
          <label htmlFor="message-name">Message name</label>
          <input id="message-name" value={messageName} onChange={event => setMessageName(event.target.value)} autoComplete="off" disabled={command.busy} />
        </div>
        <div className="field">
          <label htmlFor="message-key">Correlation key</label>
          <input id="message-key" value={correlationKey} onChange={event => setCorrelationKey(event.target.value)} autoComplete="off" disabled={command.busy} />
        </div>
        <div className="field">
          <label htmlFor="message-variables">Variables</label>
          <textarea id="message-variables" className="mono" rows={4} value={variables} placeholder='{"paymentRef": "P-593"}' spellCheck={false}
            aria-describedby="message-variables-help" onChange={event => setVariables(event.target.value)} disabled={command.busy} />
          <p id="message-variables-help" className="muted">JSON object merged into the root variables of the matching instance; blank means {'{}'}.</p>
        </div>
        <p className="muted">Consumes one matching wait. Nothing is buffered when no instance waits.</p>
        {problem && <p className="error" role="alert">{problem}</p>}
        <div className="toolbar">
          <button type="submit" className="primary" disabled={command.busy}>Send message</button>
        </div>
      </form>
      <Receipt state={command.state} onResume={command.resume} onRetry={command.retry} success={operation => {
        const result = operation.result as { instanceId?: string; revision?: number } | undefined;
        return result?.instanceId
          ? <p>Correlated with <Link to={`/instances/${encodeURIComponent(result.instanceId)}`}>{result.instanceId}</Link> at r{result.revision}.</p>
          : null;
      }} />
    </section>
  );
}
