"""Run the native e2e matrix without using any configured service or database.

The AMQP cases need a real AMQP 0-9-1 broker. Use WORKFLOW_TEST_AMQP_URL when it
is set; otherwise start a disposable broker with WORKFLOW_RABBITMQ_START_SCRIPT
(arguments: data directory and port; the last line of its output is the AMQP
URL) and stop it afterwards with WORKFLOW_RABBITMQ_STOP_SCRIPT (argument: data
directory).
"""
from contextlib import contextmanager
import os
from pathlib import Path
import socket
import subprocess
from tempfile import TemporaryDirectory

from test_schema import ROOT, check, database

BROKER_PREREQUISITE = (
    "The AMQP e2e cases need a real AMQP 0-9-1 broker (for example RabbitMQ). "
    "Set WORKFLOW_TEST_AMQP_URL to an existing broker, or set both "
    "WORKFLOW_RABBITMQ_START_SCRIPT (args: DATA_DIR PORT; prints the AMQP URL as "
    "its last line) and WORKFLOW_RABBITMQ_STOP_SCRIPT (args: DATA_DIR) to start "
    "and stop a disposable broker."
)


def free_port():
    with socket.socket() as probe:
        probe.bind(("127.0.0.1", 0))
        return probe.getsockname()[1]


@contextmanager
def amqp_broker(directory):
    url = os.environ.get("WORKFLOW_TEST_AMQP_URL")
    if url:
        yield url
        return
    start = os.environ.get("WORKFLOW_RABBITMQ_START_SCRIPT")
    stop = os.environ.get("WORKFLOW_RABBITMQ_STOP_SCRIPT")
    if not start or not stop:
        raise SystemExit(f"No AMQP broker available. {BROKER_PREREQUISITE}")
    data = directory / "rabbitmq"
    print("Starting a disposable AMQP broker.", flush=True)
    try:
        started = subprocess.run([start, data, str(free_port())], check=True,
                                 stdout=subprocess.PIPE, text=True)
        lines = [line.strip() for line in started.stdout.splitlines() if line.strip()]
        if not lines:
            raise SystemExit(f"{start} printed no AMQP URL. {BROKER_PREREQUISITE}")
        yield lines[-1]
    finally:
        subprocess.run([stop, data], check=False)


UI_DIR = ROOT.parent / "ui"


def ui_dependencies():
    """Install the browser-test dependencies the UI e2e case drives with npx."""
    if (UI_DIR / "node_modules" / "@playwright" / "test" / "package.json").exists():
        return
    print("Installing UI test dependencies (npm ci in ui/).", flush=True)
    try:
        subprocess.run(["npm", "ci", "--no-audit", "--no-fund"], cwd=UI_DIR, check=True)
    except FileNotFoundError:
        raise SystemExit("The UI e2e case needs Node.js and npm on PATH. Then install "
                         "Chromium once with `cd ui && npx playwright install --with-deps chromium`.")


def main():
    ui_dependencies()
    with TemporaryDirectory(prefix="workflow-e2e-") as temp:
        directory = Path(temp)
        with amqp_broker(directory) as broker_url:
            with database("sqlite", directory) as (sql, connection):
                check("sqlite", sql, connection)
            with database("postgres", directory) as (sql, connection):
                check("postgres", sql, connection)
                print("Schema checks passed. Running native e2e and integration tests "
                      "on SQLite and PostgreSQL with a real AMQP broker.", flush=True)
                subprocess.run(
                    ["go", "test", "-tags=e2e", "-race", "-count=1", "./..."],
                    cwd=ROOT.parent, check=True,
                    env={**os.environ, "WORKFLOW_TEST_POSTGRES_DSN": connection,
                         "WORKFLOW_TEST_AMQP_URL": broker_url},
                )


if __name__ == "__main__":
    main()
