.PHONY: e2e ui
e2e:
	python3 -B db/run_native_e2e.py

# Rebuild the embedded browser UI (ui/dist is committed so `go build` needs no Node).
ui:
	cd ui && npm ci && npm run build
