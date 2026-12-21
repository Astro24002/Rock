.DEFAULT_GOAL := help

BACKEND_DIR := backend
GO := go
DEV_STATE := $(abspath .local/controlplane-dev)
DEV_COMPOSE := docker compose --env-file $(DEV_STATE)/compose.env -f dev/controlplane/compose.yaml

.PHONY: help controlplane-test controlplane-race controlplane-build controlplane-migrate controlplane-run clean
.PHONY: controlplane-dev-init controlplane-dev-up controlplane-dev-down controlplane-dev-status controlplane-dev-logs
.PHONY: controlplane-dev-worker-up controlplane-dev-worker-down controlplane-delivery-drill

help:
	@printf '%s\n' 'Rock Control Plane commands:'
	@printf '%s\n' '  make frontend-build      Build and validate the embedded Vue bundle'
	@printf '%s\n' '  make frontend-dev        Start Vite on loopback with the Go server on port 8090'
	@printf '%s\n' '  make controlplane-test   Run control-plane tests'
	@printf '%s\n' '  make controlplane-race   Run control-plane race tests'
	@printf '%s\n' '  make controlplane-delivery-drill  Exercise delivery and restore in disposable local databases'
	@printf '%s\n' '  make controlplane-build  Build both control-plane binaries'
	@printf '%s\n' '  make controlplane-migrate Apply the dedicated control-plane migration'
	@printf '%s\n' '  make controlplane-run     Run the standalone control-plane API'
	@printf '%s\n' '  make controlplane-dev-up  Start an isolated local database and authenticated API'
	@printf '%s\n' '  make controlplane-dev-down  Stop local services, preserving data and keys'
	@printf '%s\n' '  make controlplane-dev-status  Show local service status'
	@printf '%s\n' '  make controlplane-dev-logs  Show local API logs'
	@printf '%s\n' '  make controlplane-dev-worker-up  Enable the local Docker Workspace worker'
	@printf '%s\n' '  make controlplane-dev-worker-down  Stop the worker; retain Workspace resources'

.PHONY: frontend-build frontend-dev
frontend/node_modules/.rock-installed: frontend/package-lock.json frontend/package.json
	npm --prefix frontend ci --ignore-scripts --no-audit --no-fund
	touch $@

frontend-dev: frontend/node_modules/.rock-installed
	npm --prefix frontend run dev

frontend-build: frontend/node_modules/.rock-installed
	npm --prefix frontend run build
	cd frontend && node validate.mjs --embed

controlplane-test controlplane-race controlplane-build controlplane-run controlplane-delivery-drill: frontend-build

controlplane-test:
	cd $(BACKEND_DIR) && $(GO) test ./internal/controlplane/... ./cmd/controlplane/... ./cmd/controlplane-bootstrap/... ./cmd/controlplane-worker/... ./cmd/controlplane-gateway/... ./cmd/controlplane-dev/...

controlplane-race:
	cd $(BACKEND_DIR) && $(GO) test -race ./internal/controlplane/... ./cmd/controlplane-worker/... ./cmd/controlplane-gateway/...

controlplane-delivery-drill:
	bash dev/controlplane/drill-delivery.sh

controlplane-build:
	cd $(BACKEND_DIR) && $(GO) build ./cmd/controlplane ./cmd/controlplane-bootstrap ./cmd/controlplane-worker ./cmd/controlplane-gateway

controlplane-migrate:
	@test -n "$$ROCK_CONTROL_PLANE_DATABASE_URL" || (printf '%s\n' 'ROCK_CONTROL_PLANE_DATABASE_URL is required' >&2; exit 1)
	migrate -path $(BACKEND_DIR)/controlplane/migrations -database "$$ROCK_CONTROL_PLANE_DATABASE_URL" up

controlplane-run:
	cd $(BACKEND_DIR) && $(GO) run ./cmd/controlplane

controlplane-dev-init:
	cd $(BACKEND_DIR) && $(GO) run ./cmd/controlplane-dev init -dir "$(DEV_STATE)"

controlplane-dev-up: controlplane-dev-init
	$(DEV_COMPOSE) up -d --build --wait --wait-timeout 180
	$(DEV_COMPOSE) ps

controlplane-dev-worker-up: controlplane-dev-up
	$(DEV_COMPOSE) --profile workspace-runtime up -d --build gateway worker

controlplane-dev-worker-down:
	$(DEV_COMPOSE) --profile workspace-runtime stop worker gateway

controlplane-dev-down:
	$(DEV_COMPOSE) down

controlplane-dev-status:
	$(DEV_COMPOSE) ps -a

controlplane-dev-logs:
	$(DEV_COMPOSE) logs --tail 100 api migrate seed

clean:
	rm -f $(BACKEND_DIR)/controlplane $(BACKEND_DIR)/controlplane-bootstrap
	rm -f $(BACKEND_DIR)/coverage.out
