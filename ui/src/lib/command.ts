import { useMutation, useQuery } from '@tanstack/react-query';
import { useCallback, useEffect, useRef, useState } from 'react';
import { admit, ApiError, getOperation, newKey, UnconfirmedError, type ErrorObject, type Operation } from './api';

export type CommandState =
  | { phase: 'idle' }
  | { phase: 'submitting'; key: string }
  | { phase: 'pending'; key: string; operationId: string }
  | { phase: 'succeeded'; key: string; operation: Operation }
  | { phase: 'failed'; key: string; operation: Operation }
  | { phase: 'rejected'; key: string; error: ErrorObject; status: number }
  | { phase: 'unconfirmed'; key: string; operationId?: string; message: string };

type Attempt = { path: string; body: string; key: string };

const pollTimeoutMs = 120_000;

// Polls a receipt with capped exponential backoff until it is terminal.
// Transient read failures (network, 503) keep polling; other errors stop it.
export function useOperationPolling(operationId: string | undefined) {
  return useQuery({
    queryKey: ['operation', operationId],
    queryFn: ({ signal }) => getOperation(operationId!, signal),
    enabled: Boolean(operationId),
    gcTime: 0,
    refetchInterval: query => {
      const status = query.state.data?.status;
      if (status && status !== 'PENDING') return false;
      if (query.state.error instanceof ApiError && query.state.error.status !== 503) return false;
      return Math.min(200 * 2 ** query.state.dataUpdateCount, 2000);
    },
    retry: (failures, error) => failures < 8 && !(error instanceof ApiError && error.status !== 503),
    retryDelay: failures => Math.min(250 * 2 ** failures, 2000),
  });
}

// One command per user intention. Admission is an explicit mutation without
// automatic retries; a fresh idempotency key is generated for every new
// submission and reused only to resend the identical request after its
// admission could not be confirmed. A 202 receipt is never success: the
// operation is polled until it is SUCCEEDED or FAILED.
export function useCommand(prefix: string, onTerminal?: (operation: Operation) => void | Promise<void>) {
  const [state, setState] = useState<CommandState>({ phase: 'idle' });
  const attempt = useRef<Attempt | null>(null);
  const generation = useRef(0);
  const handled = useRef<string | null>(null);
  const terminal = useRef(onTerminal);
  terminal.current = onTerminal;
  const admission = useMutation({ mutationFn: (next: Attempt) => admit(next.path, next.body, next.key), retry: false });

  const pending = state.phase === 'pending' ? state : null;
  const operation = useOperationPolling(pending?.operationId);

  useEffect(() => {
    const data = operation.data;
    if (!pending || !data || data.operationId !== pending.operationId || data.status === 'PENDING') return;
    if (handled.current === data.operationId) return;
    handled.current = data.operationId;
    const current = generation.current;
    void (async () => {
      try {
        await terminal.current?.(data);
      } catch {
        // A failed read-back does not change the command outcome.
      }
      if (current !== generation.current) return;
      setState(data.status === 'SUCCEEDED'
        ? { phase: 'succeeded', key: pending.key, operation: data }
        : { phase: 'failed', key: pending.key, operation: data });
    })();
  }, [operation.data, pending]);

  const pollFailed = pending !== null && operation.isError && operation.fetchStatus === 'idle';
  useEffect(() => {
    if (!pending) return;
    if (pollFailed) {
      setState({ phase: 'unconfirmed', key: pending.key, operationId: pending.operationId, message: String(operation.error) });
      return;
    }
    const timer = setTimeout(() => {
      setState(current => current.phase === 'pending' && current.operationId === pending.operationId
        ? { phase: 'unconfirmed', key: pending.key, operationId: pending.operationId, message: 'Still pending after two minutes' }
        : current);
    }, pollTimeoutMs);
    return () => clearTimeout(timer);
  }, [pending, pollFailed, operation.error]);

  const submit = useCallback(async (path: string, body: string) => {
    const current = ++generation.current;
    const previous = attempt.current;
    const retrySame = previous !== null && previous.path === path && previous.body === body &&
      state.phase === 'unconfirmed' && !state.operationId;
    const key = retrySame ? previous.key : newKey(prefix);
    attempt.current = { path, body, key };
    handled.current = null;
    setState({ phase: 'submitting', key });
    try {
      const receipt = await admission.mutateAsync({ path, body, key });
      if (current !== generation.current) return;
      setState({ phase: 'pending', key, operationId: receipt.operationId });
    } catch (error) {
      if (current !== generation.current) return;
      if (error instanceof ApiError) setState({ phase: 'rejected', key, error: error.error, status: error.status });
      else setState({ phase: 'unconfirmed', key, message: error instanceof UnconfirmedError || error instanceof Error ? error.message : String(error) });
    }
  }, [prefix, state, admission]);

  const resume = useCallback(() => {
    if (state.phase !== 'unconfirmed' || !state.operationId) return;
    generation.current++;
    handled.current = null;
    setState({ phase: 'pending', key: state.key, operationId: state.operationId });
  }, [state]);

  const retry = useCallback(() => {
    if (attempt.current) void submit(attempt.current.path, attempt.current.body);
  }, [submit]);

  const reset = useCallback(() => {
    generation.current++;
    attempt.current = null;
    handled.current = null;
    setState({ phase: 'idle' });
  }, []);

  const busy = state.phase === 'submitting' || state.phase === 'pending';
  return { state, submit, resume, retry, reset, busy };
}
