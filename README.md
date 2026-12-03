# workflow

A durable, API-first workflow engine in Go, with SQLite and PostgreSQL persistence.

Beware:
- Fully AI coded. Start from /docs if you want to whip your own.
- Not yet fully feature complete (missing many BPMN, DMN and forms primitives)

What is it good for then?
- PoC
- Borrow ideas
- A good start to allow AIs to build upon: decent architecture, good start of e2e testing, some perf/load/soak testing

**Run all native end-to-end (e2e) and integration tests:**

```sh
make e2e
```

This runs the R1 HTTP scenarios and AMQP command admission against the workflow
server on random loopback ports, plus the Go tests and schema checks, on
disposable local databases. No running workflow server, or database URL is needed. Prerequisites: Make, Python 3, Go with CGO and
a C compiler, local PostgreSQL server and client tools (`pg_config`, `initdb`,
`pg_ctl`, `psql`), an AMQP 0-9-1 broker such as RabbitMQ, and Node.js 22.22+
with npm. Set up the browser tests once with `make ui`, then install Chromium with
`cd ui && npx playwright install --with-deps chromium` (or without
`--with-deps` if the system libraries are already present). Run as a non-root
user so `initdb` can start. The timer scenario waits one real minute.

Provide the broker in one of two ways:

* `WORKFLOW_TEST_AMQP_URL=amqp://guest:guest@127.0.0.1:5672/` uses an existing
  broker. Tests create and delete their own uniquely named queues.
* `WORKFLOW_RABBITMQ_START_SCRIPT` and `WORKFLOW_RABBITMQ_STOP_SCRIPT` start and
  stop a disposable broker. `make e2e` calls `START DATA_DIR PORT` with a
  temporary directory and a free loopback port and uses the last line of its
  output as the AMQP URL, then calls `STOP DATA_DIR` afterwards.

Without either, `make e2e` fails before running any test. `make test`
runs the L3 broker contracts only when `WORKFLOW_TEST_AMQP_URL` is set.

**Clients.** `WORKFLOW_DATABASE_DRIVER=sqlite
WORKFLOW_DATABASE_CONNECTION=workflow.db make run` serves the API
under `/v1` and the embedded operator UI and task inbox at
`http://localhost:8080/ui/` (`WORKFLOW_HTTP_ADDRESS` changes the address).
`go run ./cmd/workflowctl --help` lists the CLI verbs, and
`go run ./cmd/workflow-mcp` is an MCP server on stdio. Both clients take
`--url` or `WORKFLOW_URL` and talk only to the public HTTP API.

**Build from source.** `make build` writes binaries to `bin/`. It shares a
frontend build step with `make run`, `make test`, and `make e2e`: install the
locked npm dependencies as needed and generate the ignored `ui/dist` bundle
if it is missing or out of date. Run `make ui` before using raw Go commands
that compile the `workflow` server, including `go test ./...`. The built
server embeds the bundle and does not need Node.js at runtime.

| Read | Use it to answer |
| --- | --- |
| [Engine architecture](docs/engine.md) | What do the terms mean? Who owns state? What must survive a crash? Why these boundaries? |
| [R1 database schema](db/README.md) | How do the Go/GORM models and versioned migrations enforce the same invariants on SQLite and PostgreSQL? |
| [Executable model profile](docs/model-profile.md) | Which BPMN, DMN, form and FEEL constructs must the importer accept, and how do they execute? |
| [Interfaces and UI](docs/interfaces.md) | What does a caller send or receive? What does an operator or task participant see? |
| [Delivery and verification](docs/delivery.md) | Which epic comes next? What can be built independently, and what observable result proves it works? |
| [Native soak testing](docs/soak-testing.md) | How do I run repeatable local or multi-machine load tests with P1-P10? |

See the [Release 1 application](acceptance/release1/) for a worked model and
[AGENTS.md](AGENTS.md) for guidance on implementing and verifying one work package.
