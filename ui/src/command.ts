import { useCallback, useEffect, useRef, useState } from 'react';
import { admit, ApiError, newKey, UnconfirmedError, waitForOperation, type ErrorObject, type Operation } from './api';

export type CommandState =
  | { phase: 'idle' }
  | { phase: 'submitting'; key: string }
  | { phase: 'pending'; key: string; operationId: string }
  | { phase: 'succeeded'; key: string; operation: Operation }
  | { phase: 'failed'; key: string; operation: Operation }
  | { phase: 'rejected'; key: string; error: ErrorObject; status: number }
  | { phase: 'unconfirmed'; key: string; operationId?: string; message: string };

type Attempt = { path: string; body: string; key: string };

// One command per user intention. A fresh idempotency key is generated for
// every new submission; the same key is reused only to retry the identical
// request after its admission could not be confirmed.
export function useCommand(prefix: string, onTerminal?: (operation: Operation) => void | Promise<void>) {
  const [state, setState] = useState<CommandState>({ phase: 'idle' });
  const attempt = useRef<Attempt | null>(null);
  const controller = useRef<AbortController | null>(null);
  const terminal = useRef(onTerminal);
  terminal.current = onTerminal;

  useEffect(() => () => controller.current?.abort(), []);

  const follow = useCallback(async (key: string, operationId: string, signal: AbortSignal) => {
    setState({ phase: 'pending', key, operationId });
    try {
      const operation = await waitForOperation(operationId, signal);
      if (signal.aborted) return;
      try {
        await terminal.current?.(operation);
      } catch {
        // A failed read-back does not change the command outcome.
      }
      if (signal.aborted) return;
      setState(operation.status === 'SUCCEEDED'
        ? { phase: 'succeeded', key, operation }
        : { phase: 'failed', key, operation });
    } catch (error) {
      if (signal.aborted) return;
      const message = error instanceof Error ? error.message : String(error);
      setState({ phase: 'unconfirmed', key, operationId, message });
    }
  }, []);

  const submit = useCallback(async (path: string, body: string) => {
    controller.current?.abort();
    const abort = new AbortController();
    controller.current = abort;
    const previous = attempt.current;
    const retrySame = previous && previous.path === path && previous.body === body && state.phase === 'unconfirmed' && !state.operationId;
    const key = retrySame ? previous.key : newKey(prefix);
    attempt.current = { path, body, key };
    setState({ phase: 'submitting', key });
    let receipt: Operation;
    try {
      receipt = await admit(path, body, key, abort.signal);
    } catch (error) {
      if (abort.signal.aborted) return;
      if (error instanceof ApiError) {
        setState({ phase: 'rejected', key, error: error.error, status: error.status });
      } else if (error instanceof UnconfirmedError) {
        setState({ phase: 'unconfirmed', key, message: error.message });
      } else {
        setState({ phase: 'unconfirmed', key, message: error instanceof Error ? error.message : String(error) });
      }
      return;
    }
    await follow(key, receipt.operationId, abort.signal);
  }, [prefix, state, follow]);

  const resume = useCallback(() => {
    if (state.phase !== 'unconfirmed' || !state.operationId) return;
    controller.current?.abort();
    const abort = new AbortController();
    controller.current = abort;
    void follow(state.key, state.operationId, abort.signal);
  }, [state, follow]);

  const retry = useCallback(() => {
    if (attempt.current) void submit(attempt.current.path, attempt.current.body);
  }, [submit]);

  const reset = useCallback(() => {
    controller.current?.abort();
    attempt.current = null;
    setState({ phase: 'idle' });
  }, []);

  const busy = state.phase === 'submitting' || state.phase === 'pending';
  return { state, submit, resume, retry, reset, busy };
}
