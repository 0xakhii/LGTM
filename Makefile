# ---------------------------------------------------------------------------
# LGTM project: local Kubernetes (kind) deployment
#   make up      -> install tools, create cluster, build + load images, deploy
#   make down    -> delete the cluster
# ---------------------------------------------------------------------------
CLUSTER       ?= lgtm
NAMESPACE     ?= lgtm
BACKEND_DIR   ?= ./backend
FRONTEND_DIR  ?= ./frontend
BACKEND_IMG   ?= lgtm-backend:local
FRONTEND_IMG  ?= lgtm-frontend:local
DASHBOARD_DIR ?= ./dashboards

KIND_VERSION    ?= v0.25.0
KUBECTL_VERSION ?= v1.31.0
INGRESS_VERSION ?= controller-v1.12.0

OS   := $(shell uname -s | tr '[:upper:]' '[:lower:]')
ARCH := $(shell uname -m | sed -e 's/x86_64/amd64/' -e 's/aarch64/arm64/')
BIN  := $(CURDIR)/bin
export PATH := $(BIN):$(PATH)

HOSTS_LINE := 127.0.0.1 lgtm.local grafana.lgtm.local ipfs.lgtm.local

.PHONY: up deps cluster images load ingress deploy hosts status urls logs restart down clean dashboards

up: deps cluster images load ingress deploy hosts urls

# ---- 1. required packages --------------------------------------------------
deps:
	@command -v curl >/dev/null || { echo "ERROR: curl is required"; exit 1; }
	@if ! command -v docker >/dev/null; then \
		if [ "$(OS)" = "linux" ]; then \
			echo ">> installing docker (sudo)"; \
			curl -fsSL https://get.docker.com | sudo sh; \
			sudo systemctl enable --now docker || true; \
		else \
			echo "ERROR: docker is required (https://docs.docker.com/engine/install/)"; exit 1; \
		fi; \
	fi
	@mkdir -p $(BIN)
	@command -v kind >/dev/null || { echo ">> installing kind $(KIND_VERSION)"; \
		curl -fsSLo $(BIN)/kind https://kind.sigs.k8s.io/dl/$(KIND_VERSION)/kind-$(OS)-$(ARCH) && chmod +x $(BIN)/kind; }
	@command -v kubectl >/dev/null || { echo ">> installing kubectl $(KUBECTL_VERSION)"; \
		curl -fsSLo $(BIN)/kubectl https://dl.k8s.io/release/$(KUBECTL_VERSION)/bin/$(OS)/$(ARCH)/kubectl && chmod +x $(BIN)/kubectl; }
	@kind version && kubectl version --client

# ---- 2. cluster ------------------------------------------------------------
cluster:
	@kind get clusters | grep -qx $(CLUSTER) || kind create cluster --config kind-config.yaml
	@kubectl config use-context kind-$(CLUSTER)

# ---- 3. images -------------------------------------------------------------
images:
	docker build -t $(BACKEND_IMG)  $(BACKEND_DIR)
	docker build -t $(FRONTEND_IMG) $(FRONTEND_DIR)

load:
	kind load docker-image $(BACKEND_IMG)  --name $(CLUSTER)
	kind load docker-image $(FRONTEND_IMG) --name $(CLUSTER)

# ---- 4. ingress controller -------------------------------------------------
ingress:
	kubectl apply -f https://raw.githubusercontent.com/kubernetes/ingress-nginx/$(INGRESS_VERSION)/deploy/static/provider/kind/deploy.yaml
	kubectl wait --namespace ingress-nginx --for=condition=ready pod \
		--selector=app.kubernetes.io/component=controller --timeout=240s

# ---- 5. whole stack (IPFS, Tempo, Loki, Prometheus, Pyroscope, Alloy, Grafana, app) ---
deploy:
	kubectl apply -f k8s/00-namespace.yaml
	kubectl apply -f $(DASHBOARD_DIR)/
	kubectl apply -f k8s/ || { echo ">> retrying (ingress webhook warming up)"; sleep 15; kubectl apply -f k8s/; }
	kubectl -n $(NAMESPACE) rollout status statefulset/ipfs --timeout=240s
	kubectl -n $(NAMESPACE) rollout status deploy/tempo deploy/loki deploy/prometheus deploy/pyroscope deploy/kube-state-metrics deploy/grafana --timeout=240s
	kubectl -n $(NAMESPACE) rollout status daemonset/alloy daemonset/node-exporter --timeout=240s
	kubectl -n $(NAMESPACE) rollout status deploy/backend deploy/frontend --timeout=240s

dashboards:
	kubectl apply -f $(DASHBOARD_DIR)/
	kubectl -n $(NAMESPACE) rollout restart deploy/grafana
	kubectl -n $(NAMESPACE) rollout status deploy/grafana --timeout=120s

hosts:
	@if grep -qw "lgtm.local" /etc/hosts && grep -qw "grafana.lgtm.local" /etc/hosts && grep -qw "ipfs.lgtm.local" /etc/hosts; then \
		echo ">> /etc/hosts already configured"; \
	else \
		echo ">> adding hosts entry (sudo)"; echo "$(HOSTS_LINE)" | sudo tee -a /etc/hosts >/dev/null; \
	fi

urls:
	@echo ""
	@echo "  App      http://lgtm.local"
	@echo "  Grafana  http://grafana.lgtm.local   (admin / admin)"
	@echo "  IPFS     http://ipfs.lgtm.local/ipfs/<cid>"
	@echo ""

# ---- helpers ---------------------------------------------------------------
status:
	kubectl -n $(NAMESPACE) get pods,svc,ingress

logs:
	kubectl -n $(NAMESPACE) logs deploy/backend -f --tail=100

# rebuild + redeploy app images only
restart: images load
	kubectl -n $(NAMESPACE) rollout restart deploy/backend deploy/frontend

down:
	-kind delete cluster --name $(CLUSTER)

clean: down
	rm -rf $(BIN)
	@echo "Remove the lgtm.local line from /etc/hosts manually if you want."
