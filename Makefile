UI_INPUTS := ui/index.html ui/tsconfig.json ui/vite.config.mts $(shell find ui/src)

.PHONY: e2e soak soak-client build run test ui

SOAK_WORKERS ?= 4
SOAK_MINUTES ?= 1
SOAK_SEED ?= 0
SOAK_URL ?=
SOAK_CLIENT_ID ?=
SOAK_LOG_DIR ?= soak-logs
SOAK_TEST_TIMEOUT ?= $(shell awk 'BEGIN { m = $(SOAK_MINUTES) + 5; printf "%dm\n", int(m) < m ? int(m) + 1 : int(m) }')

e2e: ui
	python3 -B db/run_native_e2e.py

soak: ui
	go test -tags=e2e -race -count=1 -v -timeout=$(SOAK_TEST_TIMEOUT) -run '^TestNativeSoak$$' ./cmd/workflow -args \
		-soak-workers=$(SOAK_WORKERS) -soak-minutes=$(SOAK_MINUTES) -soak-seed=$(SOAK_SEED) \
		-soak-log-dir="$(SOAK_LOG_DIR)"

soak-client: ui
	@test -n "$(SOAK_URL)" || (echo "SOAK_URL is required" >&2; exit 2)
	@test -n "$(SOAK_CLIENT_ID)" || (echo "SOAK_CLIENT_ID is required and must be unique per machine" >&2; exit 2)
	go test -tags=e2e -race -count=1 -v -timeout=$(SOAK_TEST_TIMEOUT) -run '^TestNativeSoakClient$$' ./cmd/workflow -args \
		-soak-url="$(SOAK_URL)" -soak-client-id="$(SOAK_CLIENT_ID)" \
		-soak-workers=$(SOAK_WORKERS) -soak-minutes=$(SOAK_MINUTES) -soak-seed=$(SOAK_SEED) \
		-soak-log-dir="$(SOAK_LOG_DIR)"

build: ui
	go build -o bin/ ./cmd/...

run: ui
	go run ./cmd/workflow

test: ui
	go test ./...

ui: ui/dist/index.html

ui/dist/index.html: $(UI_INPUTS) ui/node_modules/.package-lock.json
	npm --prefix ui run build

ui/node_modules/.package-lock.json: ui/package.json ui/package-lock.json
	npm --prefix ui ci --no-audit --no-fund
