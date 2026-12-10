COMPOSE_DOCKER      := docker-compose -f deploy/docker-compose.yml
COMPOSE_DOCKER_FULL := docker-compose -f deploy/docker-compose.full.yml
COMPOSE_OBS         := docker-compose -f deploy/docker-compose.observability.yml

SERVICES            ?= caas-cp caas-proxy
LOCAL_DIR           := .local-run
BIN_DIR             := bin
CAAS_AUTH_SALT      ?= caas-demo-salt-change-in-prod

.DEFAULT_GOAL := help

.PHONY: help \
	up-docker down-docker clean-docker restart-docker logs-docker ps-docker \
	up-docker-full down-docker-full clean-docker-full restart-docker-full logs-docker-full ps-docker-full \
	up-local down-local clean-local restart-local logs-local ps-local build-local \
	traffic flip-rates test build-ui

help: ## Show available targets
	@echo "CaaS Makefile"
	@echo ""
	@echo "Option 1 — Full Docker (everything in containers):"
	@echo "  make up-docker            Build & start Docker stack (SQLite, L1 cache, Prometheus, Grafana)"
	@echo "  make down-docker          Stop Docker stack"
	@echo "  make clean-docker         Stop Docker stack and remove volumes"
	@echo "  make restart-docker       Rebuild & restart Docker stack"
	@echo "  make logs-docker          Follow logs (override SERVICES='caas-cp caas-proxy')"
	@echo "  make ps-docker            Show container status"
	@echo ""
	@echo "  make up-docker-full       Build & start full prod-like Docker stack (+ Redis, Kafka, Postgres)"
	@echo "  make down-docker-full     Stop full Docker stack"
	@echo "  make clean-docker-full    Stop full Docker stack and remove volumes"
	@echo "  make restart-docker-full  Rebuild & restart full Docker stack"
	@echo "  make logs-docker-full     Follow logs for full Docker stack"
	@echo "  make ps-docker-full       Show container status for full Docker stack"
	@echo ""
	@echo "Option 2 — Hybrid Local (Prometheus & Grafana in Docker, apps running locally):"
	@echo "  make up-local             Start Prometheus & Grafana in Docker + run apps locally"
	@echo "  make down-local           Stop local apps and Docker observability containers"
	@echo "  make clean-local          Stop everything + remove .local-run/ data and Docker volumes"
	@echo "  make restart-local        Rebuild & restart local apps + observability"
	@echo "  make logs-local           Tail logs from all local app processes"
	@echo "  make ps-local             Show status of local processes and observability containers"
	@echo ""
	@echo "Demo & Development:"
	@echo "  make traffic              Run demo traffic generator (CONCURRENCY, ROUNDS, SLEEP_SEC)"
	@echo "  make flip-rates           Toggle /admin/flip-rates to trigger canary drift / circuit breaker"
	@echo "  make test                 Run Go tests and UI typecheck"
	@echo "  make build-ui             Build caas-ui production bundle"

# ---------------------------------------------------------------------------
# Option 1a: Full Docker Stack — Lightweight (deploy/docker-compose.yml)
# ---------------------------------------------------------------------------

up-docker: ## Build and start lightweight Docker stack
	$(COMPOSE_DOCKER) up --build -d
	@echo ""
	@echo "CaaS (Docker) is running:"
	@echo "  Dashboard:     http://localhost:3001"
	@echo "  Proxy:         http://localhost:8080  (admin: http://localhost:9090)"
	@echo "  Proxy HTTPBin: http://localhost:8081  (admin: http://localhost:9093)"
	@echo "  Control Plane: http://localhost:8085"
	@echo "  Demo Upstream: http://localhost:3000"
	@echo "  HTTPBin:       http://localhost:3003  (in-network: http://httpbin:80)"
	@echo "  Prometheus:    http://localhost:9091"
	@echo "  Grafana:       http://localhost:3002"

down-docker: ## Stop lightweight Docker stack
	$(COMPOSE_DOCKER) down

clean-docker: ## Stop lightweight Docker stack and delete volumes
	$(COMPOSE_DOCKER) down -v

restart-docker: ## Rebuild and restart lightweight Docker stack
	$(COMPOSE_DOCKER) down
	$(COMPOSE_DOCKER) up --build -d

logs-docker: ## Follow logs for lightweight Docker stack
	$(COMPOSE_DOCKER) logs -f $(SERVICES)

ps-docker: ## Show container status for lightweight Docker stack
	$(COMPOSE_DOCKER) ps

# ---------------------------------------------------------------------------
# Option 1b: Full Docker Stack — Production-like (deploy/docker-compose.full.yml)
# ---------------------------------------------------------------------------

up-docker-full: ## Build and start full Docker stack (+ Redis, Kafka, Postgres)
	$(COMPOSE_DOCKER_FULL) up --build -d
	@echo ""
	@echo "CaaS (Full Docker) is running:"
	@echo "  Dashboard:     http://localhost:3001"
	@echo "  Proxy:         http://localhost:8080  (admin: http://localhost:9090)"
	@echo "  Control Plane: http://localhost:8085"
	@echo "  Demo Upstream: http://localhost:3000"
	@echo "  HTTPBin:       http://localhost:3003  (in-network: http://httpbin:80)"
	@echo "  Prometheus:    http://localhost:9091"
	@echo "  Grafana:       http://localhost:3002"
	@echo "  Redis:         localhost:6379"
	@echo "  PostgreSQL:    localhost:5432"
	@echo "  Kafka:         localhost:9092"

down-docker-full: ## Stop full Docker stack
	$(COMPOSE_DOCKER_FULL) down

clean-docker-full: ## Stop full Docker stack and delete volumes
	$(COMPOSE_DOCKER_FULL) down -v

restart-docker-full: ## Rebuild and restart full Docker stack
	$(COMPOSE_DOCKER_FULL) down
	$(COMPOSE_DOCKER_FULL) up --build -d

logs-docker-full: ## Follow logs for full Docker stack
	$(COMPOSE_DOCKER_FULL) logs -f $(SERVICES)

ps-docker-full: ## Show container status for full Docker stack
	$(COMPOSE_DOCKER_FULL) ps

# ---------------------------------------------------------------------------
# Option 2: Hybrid Local (Prometheus & Grafana in Docker, apps on host)
# ---------------------------------------------------------------------------

build-local: ## Build local Go binaries into bin/
	@mkdir -p $(BIN_DIR)
	cd demo-upstream && go build -o ../$(BIN_DIR)/demo-upstream .
	cd caas-cp && go build -o ../$(BIN_DIR)/caas-cp .
	cd caas-proxy && go build -o ../$(BIN_DIR)/caas-proxy .
	@if [ ! -d caas-ui/node_modules ]; then cd caas-ui && npm install; fi

up-local: build-local ## Start Prometheus & Grafana in Docker and run apps locally
	@mkdir -p $(LOCAL_DIR)
	$(COMPOSE_OBS) up -d
	@set -e; \
	for svc in demo-upstream httpbin caas-cp caas-proxy caas-ui; do \
		if [ -f "$(LOCAL_DIR)/$$svc.pid" ] && kill -0 "$$(cat $(LOCAL_DIR)/$$svc.pid)" 2>/dev/null; then \
			echo "$$svc is already running (PID $$(cat $(LOCAL_DIR)/$$svc.pid)). Run 'make down-local' first."; \
			exit 1; \
		fi; \
	done
	@nohup ./$(BIN_DIR)/demo-upstream > $(LOCAL_DIR)/demo-upstream.log 2>&1 & echo $$! > $(LOCAL_DIR)/demo-upstream.pid
	@nohup ./$(BIN_DIR)/caas-cp -config deploy/caas-cp.local.yaml > $(LOCAL_DIR)/caas-cp.log 2>&1 & echo $$! > $(LOCAL_DIR)/caas-cp.pid
	@sleep 1
	@CAAS_AUTH_SALT="$(CAAS_AUTH_SALT)" nohup ./$(BIN_DIR)/caas-proxy -config deploy/caas-proxy.local.yaml > $(LOCAL_DIR)/caas-proxy.log 2>&1 & echo $$! > $(LOCAL_DIR)/caas-proxy.pid
	@(cd caas-ui && { nohup ./node_modules/.bin/vite --port 3001 > ../$(LOCAL_DIR)/caas-ui.log 2>&1 & echo $$! > ../$(LOCAL_DIR)/caas-ui.pid; })
	@echo ""
	@echo "CaaS (Local apps + Docker Prometheus/Grafana) is running:"
	@echo "  Dashboard (local):     http://localhost:3001"
	@echo "  Proxy (local):         http://localhost:8080  (admin: http://localhost:9090)"
	@echo "  Control Plane (local): http://localhost:8085"
	@echo "  Demo Upstream (local): http://localhost:3000"
	@echo "  HTTPBin (docker):      http://localhost:3003"
	@echo "  Prometheus (docker):   http://localhost:9091"
	@echo "  Grafana (docker):      http://localhost:3002"
	@echo ""
	@echo "  Logs: make logs-local   |   Stop: make down-local"

down-local: ## Stop local app processes and Docker observability containers
	@for svc in caas-ui caas-proxy caas-cp demo-upstream; do \
		if [ -f "$(LOCAL_DIR)/$$svc.pid" ]; then \
			pid=$$(cat "$(LOCAL_DIR)/$$svc.pid"); \
			if kill -0 "$$pid" 2>/dev/null; then \
				echo "Stopping $$svc (PID $$pid)..."; \
				kill "$$pid" 2>/dev/null || true; \
			fi; \
			rm -f "$(LOCAL_DIR)/$$svc.pid"; \
		fi; \
	done
	$(COMPOSE_OBS) down

clean-local: down-local ## Stop everything and clean local data + observability volumes
	$(COMPOSE_OBS) down -v
	rm -rf $(LOCAL_DIR)

restart-local: down-local up-local ## Rebuild and restart local apps + Docker observability

logs-local: ## Tail logs of all local app processes
	@tail -f $(LOCAL_DIR)/*.log

ps-local: ## Show status of local app processes and Docker observability containers
	@echo "=== Local Services ==="
	@for svc in demo-upstream caas-cp caas-proxy caas-ui; do \
		if [ -f "$(LOCAL_DIR)/$$svc.pid" ] && kill -0 "$$(cat $(LOCAL_DIR)/$$svc.pid)" 2>/dev/null; then \
			printf "  %-15s RUNNING (PID %s)\n" "$$svc" "$$(cat $(LOCAL_DIR)/$$svc.pid)"; \
		else \
			printf "  %-15s STOPPED\n" "$$svc"; \
		fi; \
	done
	@echo ""
	@echo "=== Docker Observability ==="
	@$(COMPOSE_OBS) ps

# ---------------------------------------------------------------------------
# Demo & Development
# ---------------------------------------------------------------------------

traffic: ## Run demo traffic generator against caas-proxy
	./demo-upstream/traffic_gen.sh

flip-rates: ## Toggle /admin/flip-rates on demo-upstream
	./demo-upstream/traffic_gen.sh --flip-rates

test: ## Run Go unit tests and UI typecheck
	cd caas-shared && go test ./...
	cd caas-proxy && go test ./...
	cd caas-cp && go test ./...
	cd caas-ui && npm run typecheck

build-ui: ## Build caas-ui production bundle
	cd caas-ui && npm run build
