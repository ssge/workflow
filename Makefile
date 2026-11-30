UI_INPUTS := ui/index.html ui/tsconfig.json ui/vite.config.mts $(shell find ui/src)

.PHONY: e2e build run test ui
e2e: ui
	python3 -B db/run_native_e2e.py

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
