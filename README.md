*This project has been created as part of the 42 curriculum by ojamal.*

# LGTM — Looks Good To Monitor

> "Looks Good To Me" is what you say when you actually know what's going on.

## Description

**LGTM** is a small online code playground (think "mini Compiler Explorer") built to be **fully observable**.
A user writes a program in the browser, the backend compiles it to **WebAssembly**, runs it in a sandbox, uploads the
source and its output to **IPFS**, and returns the result together with a **CID** and a **trace ID**.

The goal of the project is not the playground itself but what surrounds it: every execution is measured, traced and
logged, and the three signals are **correlated** so you can jump from a slow data point on a graph, to the exact
trace, to the exact log lines. The whole infrastructure runs on a local Kubernetes cluster and is deployed with one
`make` command.

### Overview

- **Web app** (React + Monaco editor): pick a language, edit code, run it, see stdout/stderr, timings, CID and trace link.
- **Backend** (Go + Gin): compiles to WASM, runs it with [wazero](https://wazero.io/) under strict limits, uploads to IPFS.
- **IPFS (Kubo)**: stores a directory with the source code and its output, served by a local gateway.
- **LGTM stack**: Grafana, Loki (logs), Tempo (traces), Prometheus (metrics), Grafana Alloy (telemetry pipeline).
- **Kubernetes** (kind) + ingress-nginx, reachable at `lgtm.local`, `grafana.lgtm.local` and `ipfs.lgtm.local`.

### Features

- Languages: **Go** (TinyGo), **Rust** (`wasm32-wasip1`), **C** and **C++** (wasi-sdk/clang), **Python**.
- Sandbox limits: **5 s** run timeout, **10 MiB** memory, **10 KiB** output (compile timeout 20 s).
- Each run is identified by a **code hash** (SHA-256 prefix) and, once uploaded, by its **IPFS CID**.
- Traces with the spans: HTTP request (root) → compilation → WASM execution → IPFS upload; errors mark the trace.
- Two provisioned Grafana dashboards (metrics and traces), with exemplars and log correlation.

### Architecture

```
                         ┌──────────────── Kubernetes (kind) ────────────────┐
 Browser ──► ingress ──► │ frontend (nginx) ──/api──► backend (Go) ──► IPFS  │
 lgtm.local   nginx      │                              │  │  │               │
 grafana.lgtm.local      │                  traces OTLP │  │  │ logs (stdout) │
 ipfs.lgtm.local         │                              ▼  │  ▼               │
                         │  Alloy ──► Tempo        /metrics│ Alloy ──► Loki   │
                         │                       Prometheus◄┘                 │
                         │                  Grafana (Tempo + Loki + Prometheus)│
                         └───────────────────────────────────────────────────┘
```

| Component | Role |
|---|---|
| `backend/` | Go API: compile, sandboxed run, IPFS upload, OpenTelemetry traces/metrics, JSON logs |
| `frontend/` | React + Vite + Monaco, served by nginx (proxies `/api/`) |
| `k8s/` | Manifests: IPFS, Tempo, Lokdi, Prometheus, Alloy, Grafana, app, ingress |
| `dashboards/` | Grafana dashboards as ConfigMaps (provier, metrics, traces) |
| `kind-config.yaml` | kind cluster with ports 80/443 mapped to the host |

## Instructions

### Prerequisites

- Linux (or macOS) with **Docker** installed and running.
- `curl`, `make`, and `sudo` rights (to add a line to `/etc/hosts`).
- Ports **80** and **443** free on the host.
- Internet access during the first run (tool downloads, image pulls, toolchains inside the backend image).

`kind` and `kubectl` are installed automatically into `./bin` if they are not already on your `PATH`.

### Run everything

```bash
make up
```

This installs the missing tools, creates the kind cluster, builds and loads the backend/frontend images, installs
ingress-nginx, deploys the whole stack, and adds this line to `/etc/hosts`:

```
127.0.0.1 lgtm.local grafana.lgtm.local ipfs.lgtm.local
```

The first run takes several minutes (the backend image downloads Rust, TinyGo and wasi-sdk).

| Service | URL |
|---|---|
| Web application | http://lgtm.local |
| Grafana | http://grafana.lgtm.local (user `admin`, password `admin`) |
| IPFS gateway | http://ipfs.lgtm.local/ipfs/&lt;cid&gt; |

> Use `http://` explicitly: there is no TLS configured and some browsers try HTTPS first.

### Makefile targets

| Target | Description |
|---|---|
| `make up` | Full setup: tools, cluster, images, ingress, deploy, hosts |
| `make deploy` | (Re)apply the manifests in `k8s/` and `dashboards/` |
| `make dashboards` | Re-apply the dashboards and restart Grafana to reload them |
| `make restart` | Rebuild the app images, reload them into kind and restart the pods |
| `make status` | Show pods, services and ingresses |
| `make logs` | Follow the backend logs |
| `make down` | Delete the cluster |
| `make clean` | `down` + remove `./bin` |

Variables can be overridden, e.g. `make up CLUSTER=lgtm BACKEND_DIR=./backend`.

### Usage example

1. Open http://lgtm.local, choose **C**, keep the example program and click **Run**.
2. The result shows stdout, timings per stage, the **CID** and the trace ID.
3. Open `http://ipfs.lgtm.local/ipfs/<cid>/output.txt` to read the stored output.
4. Open Grafana → Dashboards → **LGTM** and watch the counters and graphs move.
5. Run a program that fails (non-zero exit, divide by zero, infinite loop, compile error) and see it appear in
   the failed-executions counter, the "failures by stage" panel and the error-traces table.

### Observability

**Dashboard "Metrics"**: total, successful and failed executions (OpenTelemetry Metrics API → Prometheus),
executions per minute by language, failures by stage, success rate, average time per stage.

**Dashboard "Traces"**: execution duration over time (p50/p95/mean), mean and longest execution, slowest executions
and failed executions tables (TraceQL), backend logs, time per stage.

**Correlation**

- Clicking an **exemplar** dot on a duration graph opens the corresponding trace in Tempo.
- In a trace, **Logs for this span** opens the matching Loki logs (filtered on the trace ID).
- A `trace_id` in a log line links back to its trace.
- Root spans carry `run.language`, `run.code_hash` and `ipfs.cid` to identify the executed code; failed runs set the span status to error.

### Troubleshooting

- **`lgtm.local` does not resolve but `grafana.lgtm.local` does**: `.local` is reserved for mDNS and some systems
  query it before `/etc/hosts`. In `/etc/nsswitch.conf`, make sure the `hosts:` line starts with `files`
  (`hosts: files ...`). Check with `getent hosts lgtm.local`.
- **Nginx 404 on `localhost`**: expected. Ingress rules match the host names above, not `localhost`.
- **CID not reachable from public gateways**: the node runs behind NAT (cluster, VM, school/home network), so
  other peers cannot dial it. The local gateway `ipfs.lgtm.local` always serves the content stored on the node.
  For public availability, expose port 4001 on a host with a public IP or pin the CID to a remote pinning service.
  Note that `ipfs.io` no longer serves plain HTTP requests (service-worker gateway only).
- **A pod does not start**: `make status`, then `kubectl -n lgtm describe pod <name>`.

## Technical choices

- **kind** for the cluster: runs in Docker, scriptable from a Makefile, no VM.
- **wazero** as WASM runtime: pure Go, no CGO, supports memory limits and WASI.
- **Prometheus** is used for the metrics role of the stack; it scrapes the backend's `/metrics` in OpenMetrics format
  with exemplar storage enabled.
- **Grafana Alloy** is the telemetry pipeline: it receives OTLP traces from the backend and forwards them to Tempo,
  and ships pod logs to Loki through the Kubernetes API.
- The IPFS **RPC API (port 5001) stays cluster-internal**; only the gateway (8080) is exposed through the ingress.
- Python runs as a native `python3` subprocess inside the backend container (with timeout and output cap), unlike the
  other languages, which run as WebAssembly modules.

## Resources

**Kubernetes and tooling**

- [kind documentation](https://kind.sigs.k8s.io/)
- [Kubernetes documentation](https://kubernetes.io/docs/home/)
- [ingress-nginx documentation](https://kubernetes.github.io/ingress-nginx/)

**Observability**

- [OpenTelemetry — Go](https://opentelemetry.io/docs/languages/go/)
- [Grafana Tempo](https://grafana.com/docs/tempo/latest/) and [TraceQL](https://grafana.com/docs/tempo/latest/traceql/)
- [Grafana Loki](https://grafana.com/docs/loki/latest/)
- [Prometheus](https://prometheus.io/docs/introduction/overview/) and [exemplar storage](https://prometheus.io/docs/prometheus/latest/feature_flags/#exemplars-storage)
- [Grafana Alloy](https://grafana.com/docs/alloy/latest/)
- [Grafana — exemplars](https://grafana.com/docs/grafana/latest/fundamentals/exemplars/) and [provisioning](https://grafana.com/docs/grafana/latest/administration/provisioning/)

**IPFS**

- [IPFS documentation](https://docs.ipfs.tech/)
- [Kubo RPC API reference](https://docs.ipfs.tech/reference/kubo/rpc/)

**WebAssembly and compilers**

- [wazero](https://wazero.io/)
- [WASI SDK](https://github.com/WebAssembly/wasi-sdk)
- [TinyGo](https://tinygo.org/docs/)
- [Rust — WASI targets](https://doc.rust-lang.org/rustc/platform-support/wasm32-wasip1.html)

**Application**

- [Gin web framework](https://gin-gonic.com/docs/)
- [React](https://react.dev/), [Vite](https://vite.dev/) and [Monaco editor](https://microsoft.github.io/monaco-editor/)

### Use of AI

AI (Claude, by Anthropic) was used as an assistant during the project, for the following tasks:

- **Debugging**: reading a Go stack trace and identifying that the logger was never initialised (nil-pointer panic),
  and finding that `recordExecutionMetrics` was never called.
- **IPFS troubleshooting**: understanding why CIDs were not reachable from public gateways (NAT, relays, DHT client
  mode) and how to test retrieval.
- **Learning**: explaining the differences between kind, minikube and k3s, and suggesting test programs that fail at runtime.

All AI-generated content was reviewed, tested and adapted by the project authors, who remain responsible for it.
The application code of the backend and the frontend was written by the authors.