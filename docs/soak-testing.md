# Native soak testing

The native soak runner repeatedly executes the P1-P10 acceptance workflows
against the public HTTP API. It is intended for local concurrency checks and
multi-machine load runs, not as a replacement for `make e2e`.

Both modes run with the Go race detector and create a random batch of process
instances repeatedly until the configured duration expires. Each worker deploys
the complete acceptance bundle set under its own process-key namespace, starts
instances from several workflows, then advances and completes them in a random
order.

## Parameters

| Make variable | Default | Meaning |
| --- | ---: | --- |
| `SOAK_WORKERS` | `4` | Concurrent worker goroutines on this machine |
| `SOAK_MINUTES` | `1` | Maximum run duration in minutes |
| `SOAK_SEED` | `0` | Replay seed; `0` generates and logs a cryptographically random seed |
| `SOAK_URL` | - | URL of an existing workflow server; client mode only |
| `SOAK_CLIENT_ID` | - | Unique client-machine identifier; client mode only |
| `SOAK_LOG_DIR` | `soak-logs` | Parent directory for rotating run and worker logs |
| `SOAK_TEST_TIMEOUT` | `SOAK_MINUTES + 5` rounded up | Go test process timeout |

Use a positive integer for `SOAK_WORKERS`. `SOAK_MINUTES` accepts a positive
fractional value, which is useful for smoke checks.
`make soak` and `make soak-client` derive `SOAK_TEST_TIMEOUT` as a five-minute
buffer over the requested run duration, rounded up to whole minutes. Override
it with a Go duration such as `SOAK_TEST_TIMEOUT=2h` when more shutdown or
diagnostic time is needed.

Soak requests retry transient client timeouts and HTTP `503`/`504` responses at
most five times in total. The delay grows exponentially from 250 milliseconds
up to two seconds and receives seeded 50-100% jitter, preventing synchronized
retries across clients. Each retry logs its method, path, failed outcome and
delay. Other status codes, terminal operation failures, and failures after the
fifth attempt stop the client normally.

## Local mode

Local mode starts a clean native SQLite server and stops it after the run:

```sh
make soak
```

For a named-duration concurrent run:

```sh
make soak \
  SOAK_WORKERS=8 \
  SOAK_MINUTES=10 \
  SOAK_SEED=424242
```

The SQLite database is temporary. No external database, broker, or separately
running workflow server is required.

## Multi-machine mode

Start a native workflow server on the server host using a database intended for
the test:

```sh
WORKFLOW_DATABASE_DRIVER=postgres \
WORKFLOW_DATABASE_CONNECTION="$POSTGRES_DSN" \
WORKFLOW_HTTP_ADDRESS=:8080 \
make run
```

Then start one client process on each load machine:

```sh
make soak-client \
  SOAK_URL=http://workflow-server.example:8080 \
  SOAK_CLIENT_ID=load-host-1 \
  SOAK_WORKERS=8 \
  SOAK_MINUTES=10 \
  SOAK_SEED=424242
```

Choose a distinct, stable `SOAK_CLIENT_ID` on every machine. The client hashes
this value into its process-key namespace, so multiple clients can safely deploy
the same acceptance definitions to one server without overwriting each other's
heads. A stable ID and the same seed reproduce the process-key prefix and
random action sequence.

Client mode does not create, start, stop, migrate, or clean the server database.
It expects the URL to expose the public `/v1` API and requires the existing
server to be ready before the run's readiness deadline.

## Logging and replay

The terminal reports only the cumulative number of successfully completed
test instances, periodically and at shutdown. The final line also prints the
log directory. Detailed logs are written below `SOAK_LOG_DIR/<run-name>/`:

- The master seed, worker count, and duration
- Every worker's derived seed
- The worker process-key prefix
- `ATTEMPT` and `SUCCESS` entries for deployments, starts, task queries,
  submissions, completions, and batches
- The worker that requests cancellation after an error

Each worker has its own log stream, rotated as `worker-XX-seed-0000.log`,
`worker-XX-seed-0001.log`, and so on. Every file contains at most 1,000 lines.
Retries and run-level cancellation details go into the separately rotated
`run-*.log` stream.

Preserve the log when a run fails. Re-run with the logged master seed, the same
worker count, and the same client ID to replay that client's random sequence.
Timing and scheduler interleaving are not reproduced exactly.

## Failure and cleanup

An operation failure cancels all workers belonging to the same local runner.
The main goroutine waits for those workers to return and then fails the test with
the original error. In multi-machine mode, only the machine that observes an
error stops; no coordination protocol runs between clients, and other clients
continue until their own duration or failure.

The local flavor waits for its server to stop and removes its temporary database
with the test cleanup. The client flavor leaves the server and its database
unchanged.

Duration expiry also cancels active workers. Operations interrupted during that
normal shutdown do not count as failures.

## Examples

Short local smoke run:

```sh
make soak SOAK_WORKERS=2 SOAK_MINUTES=0.05 SOAK_SEED=1
```

Two clients using different namespaces:

```sh
# machine A
make soak-client SOAK_URL=http://workflow-server:8080 \
  SOAK_CLIENT_ID=load-a SOAK_WORKERS=4 SOAK_MINUTES=5

# machine B
make soak-client SOAK_URL=http://workflow-server:8080 \
  SOAK_CLIENT_ID=load-b SOAK_WORKERS=4 SOAK_MINUTES=5
```

Run the regular correctness matrix separately:

```sh
make e2e
```
