*This project has been created as part of the 42 curriculum by ojamal.*

# LGTM — Looks Good To Monitor

> "Looks Good To Me" is what you say when you actually know what's going on.

## Description

**LGTM** is an observable WebAssembly code playground built to run inside a local Kubernetes cluster.
A user writes a program in the browser, the backend compiles it to **WebAssembly**, executes it inside a capability-restricted **WASI** sandbox, packages the source code and output into an **IPFS** directory, and returns the execution result alongside the **CID** and **trace ID**.

The core goal is end-to-end **observability**: every run emits OpenTelemetry metrics, distributed traces, structured JSON logs, and continuous CPU/memory profiles — all correlated in Grafana so you can jump from a metric exemplar to its trace, to its span logs, and to the exact CPU/memory flamegraph for that span.

### Overview

- **Web app** (React + Monaco editor): choose a language, edit code, run it, inspect stdout/stderr, per-stage timings, IPFS CID, trace link, and short share URLs.
- **Backend** (Go + Gin): compiles Go, Rust, C, and C++ to WASM and runs them — plus Python via a CPython WASI binary — inside [wazero](https://wazero.io/) under strict capability limits, then uploads to IPFS.
- **IPFS (Kubo)**: stores a pinned directory containing the source file and `output.txt`, served via `ipfs.lgtm.local` and instrumented with OpenTelemetry tracing.
- **LGTM + P stack**: Grafana, Loki (logs), Tempo (traces), Prometheus (metrics with exemplars), Pyroscope (continuous CPU & memory profiling), and Grafana Alloy (telemetry collector & log shipper).
- **Kubernetes** (`kind`) + `ingress-nginx`, exposing `lgtm.local`, `grafana.lgtm.local`, and `ipfs.lgtm.local`.

### Features

- **Polyglot WASI runtime**: **Go** (TinyGo), **Rust** (`wasm32-wasip1`), **C** and **C++** (`wasi-sdk` clang/clang++), and **Python** (`python-3.12.0.wasm`).
- **Sandbox limits**: **5 s** execution timeout, **10 MiB** memory cap for compiled WASM languages (**128 MiB** for the CPython WASI interpreter), **10 KiB** combined stdout/stderr output cap (cancelling execution immediately on overflow), **64 KiB** max code size, **20 s** compile timeout, no network sockets, and no host filesystem mounts.
- **Run identification & error tracking**: SHA-256 code hash (`run.code_hash`), language (`run.language`), and IPFS CID (`ipfs.cid`) on root spans; both user-code failures and service failures (e.g., IPFS unreachable) mark traces as `error` and increment `executions_failed_total`.
- **Four provisioned Grafana dashboards**: Metrics, Traces, Kubernetes infrastructure, and Performance Profiling.

### Bonus Features

1. **Deep IPFS Integration**: Kubo exports OTLP traces to Alloy/Tempo (`OTEL_TRACES_EXPORTER=otlp`), linking W3C `traceparent` spans from `ipfs.upload` and `ipfs.network_propagation` (`/api/v0/routing/provide` + swarm peer check) with Kubo's internal spans, plus `ipfs_propagation_duration_ms` metrics.
2. **Infrastructure Observability**: `kube-state-metrics`, `node-exporter`, and kubelet cAdvisor scraping feed a dedicated **LGTM - Kubernetes infrastructure** dashboard tracking cluster CPU/memory, node network/disk, pod phases, container restarts, and memory-vs-limit ratios.
3. **Polyglot Platform**: Five languages (Go, Rust, C, C++, Python) all executing inside sandboxed WASI modules via `wazero` with a shared compilation cache.
4. **Social Sharing**: Short 12-character SHA-256 share links (`#share=<key>`) stored via IPFS MFS (`/shares/<key>.json`) with a dedicated read-only viewer and one-click "Open in playground".
5. **Performance Profiling**: Grafana Pyroscope + `pyroscope-go` + `otel-profiling-go` collect continuous CPU, allocation, in-use memory, and goroutine profiles linked directly to Tempo spans (`Traces to Profiles`) and visualized in **LGTM - Performance Profiling**.

### Architecture

```
                         ┌──────────────────── Kubernetes (kind) ────────────────────┐
 Browser ──► ingress ──► │ frontend (nginx) ──/api──► backend (Go + wazero) ──► IPFS │
 lgtm.local   nginx      │                              │    │    │    │         │   │
 grafana.lgtm.local      │                       OTLP   │    │    │    │ pprof   │OTLP
 ipfs.lgtm.local         │                       traces │    │    │    ▼         │   │
                         │                              ▼    │    │ Pyroscope ◄──┼───┘
                         │  Alloy ──────────────────► Tempo  │    │              │
                         │   ▲ (pod logs)               │    │    ▼ (stdout)     │
                         │   └──────────────────────────┼────┴──► Loki           │
                         │  Prometheus (/metrics + k8s)◄┘                        │
                         │  Grafana (Prometheus + Tempo + Loki + Pyroscope)      │
                         └───────────────────────────────────────────────────────┘
```

| Component | Role |
|---|---|
| `backend/` | Go API: compile, sandboxed WASI run, IPFS upload/sharing, OTel traces/metrics, Pyroscope profiles, JSON logs |
| `frontend/` | React + Vite + Monaco (bundled locally), served by nginx (proxies `/api/` and `/ipfs/`) |
| `k8s/` | Manifests: Namespace, IPFS, Tempo, Loki, Prometheus, `kube-state-metrics`, `node-exporter`, Pyroscope, Alloy, Grafana, app, ingress |
| `dashboards/` | Grafana dashboards as ConfigMaps (provider, metrics, traces, kubernetes, profiling) |
| `kind-config.yaml` | `kind` cluster mapping host ports `80`, `443`, and `4001` (TCP/UDP) |

## Instructions

### Prerequisites

- Linux (or macOS) with `curl`, `make`, and `sudo` rights (for `/etc/hosts`, and Docker installation on Linux if missing).
- Ports **80**, **443**, and **4001** available on the host.
- Internet access on the first run to pull container images and download `kind`, `kubectl`, and WASM toolchains inside the backend image build.

`kind` and `kubectl` are installed automatically into `./bin` if not already on `PATH`.

### Run everything

```bash
make up
```

This checks/installs dependencies, creates the `kind` cluster, builds and loads the backend and frontend images, installs `ingress-nginx`, deploys all manifests and dashboards, waits for every rollout, and adds this line to `/etc/hosts`:

```
127.0.0.1 lgtm.local grafana.lgtm.local ipfs.lgtm.local
```

> The first run takes several minutes because the backend Dockerfile downloads Rust, TinyGo, `wasi-sdk`, and `python-3.12.0.wasm`.

| Service | URL |
|---|---|
| Web application | http://lgtm.local |
| Grafana | http://grafana.lgtm.local (user `admin`, password `admin`) |
| IPFS gateway | http://ipfs.lgtm.local/ipfs/&lt;cid&gt; |

> Use `http://` explicitly: no TLS certificate is configured and some browsers upgrade to HTTPS automatically.

### Makefile targets

| Target | Description |
|---|---|
| `make up` | Full setup: tools, cluster, images, ingress, deploy, hosts |
| `make deploy` | (Re)apply the manifests in `k8s/` and `dashboards/` and wait for rollouts |
| `make dashboards` | Re-apply `dashboards/` and restart Grafana |
| `make restart` | Rebuild app images, reload into `kind`, and restart `backend`/`frontend` |
| `make status` | Show pods, services, and ingresses in namespace `lgtm` |
| `make logs` | Follow `backend` logs |
| `make down` | Delete the `kind` cluster |
| `make clean` | Delete the cluster and remove `./bin` |

Variables can be overridden, e.g. `make up CLUSTER=lgtm BACKEND_DIR=./backend`.

### Usage example

1. Open http://lgtm.local, select **C** (or Go/Rust/C++/Python), and click **Run** (or press `Ctrl+Enter`).
2. Inspect stdout, per-stage timings, the **IPFS CID**, and the **Trace ID** (with a direct link to Grafana Explore).
3. Open `http://ipfs.lgtm.local/ipfs/<cid>/output.txt` (or test `https://inbrowser.link/ipfs/<cid>` from another network).
4. Open Grafana → Dashboards → **LGTM** to inspect **Metrics**, **Traces**, **Kubernetes infrastructure**, and **Performance Profiling**.
5. Test failure paths (compile error, panic/non-zero exit, infinite loop timeout, >10 KiB output flood, >10 MiB allocation, or scaling `ipfs` to 0 replicas) and observe the error counters, failed-stage bars, and error traces.

### Observability & Correlation

- **Metrics**: `executions_total`, `executions_success_total`, `executions_failed_total`, and duration histograms via the OpenTelemetry Metrics API scraped in OpenMetrics format by Prometheus with exemplar storage enabled.
- **Traces**: Root HTTP span (`otelgin`) → `compile.wasm` (for compiled languages) → `wasm.execute` → `ipfs.upload` → `ipfs.network_propagation` + Kubo OTLP spans.
- **Correlation**:
  - Click an **exemplar** dot on a duration graph to open the exact trace in Tempo.
  - Inside a Tempo span, click **Logs for this span** to view matching Loki JSON logs, or **Profiles for this span** to open the Pyroscope flamegraph.
  - Click a `TraceID` link inside Loki logs to jump back to Tempo.

### Troubleshooting

- **`lgtm.local` does not resolve**: `.local` is reserved for mDNS on some systems. Ensure `/etc/nsswitch.conf` lists `files` before `mdns*` on the `hosts:` line, and verify with `getent hosts lgtm.local`.
- **Nginx 404 on `localhost`**: Expected — Ingress routes match `lgtm.local`, `grafana.lgtm.local`, and `ipfs.lgtm.local` by `Host` header.
- **CID not reachable from public gateways**: If the host/VM is behind NAT without public port `4001` forwarding or IPv6, external peers cannot dial the local Kubo node. Local gateway `ipfs.lgtm.local` always works; for public gateway verification during defense, expose port `4001` on a publicly reachable network (e.g., hotspot/VPS) or pin the CID remotely.
- **Pod fails to start**: Run `make status` and `kubectl -n lgtm describe pod <name>`.

## Technical choices

- **`kind` for local Kubernetes**: Runs Kubernetes control-plane nodes as Docker containers, avoiding nested-VM overhead when the entire project runs inside the evaluation virtual machine.
- **`wazero` as WASI runtime**: Pure Go, zero CGO, supports `WithMemoryLimitPages`, `WithCloseOnContextDone`, compilation caching, and capability-based `wasi_snapshot_preview1` isolation (no host filesystem or socket capabilities granted).
- **Sandboxed Python via WASI**: Python executes using a prebuilt CPython WASI module (`python-3.12.0.wasm`) inside `wazero` rather than as a native `python3` subprocess, preserving the same capability sandbox as compiled languages (with a 128 MiB memory ceiling for the interpreter runtime).
- **Prometheus + OpenTelemetry Metrics**: Backend exposes OpenMetrics `/metrics` scraped by Prometheus with `--enable-feature=exemplar-storage` so `trace_id` exemplars attach directly to histogram buckets.
- **Grafana Alloy**: Receives OTLP (gRPC `:4317` and HTTP `:4318`) traces from the backend and Kubo and ships pod logs to Loki via the Kubernetes API.
- **Grafana Pyroscope**: Collects continuous pprof profiles and correlates spans via `otel-profiling-go`.
- **IPFS security boundary**: The Kubo RPC API (`5001`) stays cluster-internal; only the read-only gateway (`8080`) is exposed through Ingress and swarm (`4001`) is mapped for peer connectivity.

## Resources

**Kubernetes & Tooling**
- [kind documentation](https://kind.sigs.k8s.io/)
- [Kubernetes documentation](https://kubernetes.io/docs/home/)
- [ingress-nginx documentation](https://kubernetes.github.io/ingress-nginx/)

**Observability & Profiling**
- [OpenTelemetry — Go](https://opentelemetry.io/docs/languages/go/)
- [Grafana Tempo](https://grafana.com/docs/tempo/latest/) and [TraceQL](https://grafana.com/docs/tempo/latest/traceql/)
- [Grafana Loki](https://grafana.com/docs/loki/latest/)
- [Prometheus](https://prometheus.io/docs/introduction/overview/) and [exemplar storage](https://prometheus.io/docs/prometheus/latest/feature_flags/#exemplars-storage)
- [Grafana Alloy](https://grafana.com/docs/alloy/latest/)
- [Grafana Pyroscope](https://grafana.com/docs/pyroscope/latest/) and [otel-profiling-go](https://github.com/grafana/otel-profiling-go)
- [Grafana — exemplars](https://grafana.com/docs/grafana/latest/fundamentals/exemplars/) and [provisioning](https://grafana.com/docs/grafana/latest/administration/provisioning/)

**IPFS**
- [IPFS documentation](https://docs.ipfs.tech/)
- [Kubo RPC API reference](https://docs.ipfs.tech/reference/kubo/rpc/)

**WebAssembly & Compilers**
- [wazero](https://wazero.io/)
- [WASI SDK](https://github.com/WebAssembly/wasi-sdk)
- [TinyGo](https://tinygo.org/docs/)
- [Rust — WASI targets](https://doc.rust-lang.org/rustc/platform-support/wasm32-wasip1.html)

**Application**
- [Gin web framework](https://gin-gonic.com/docs/)
- [React](https://react.dev/), [Vite](https://vite.dev/), and [Monaco editor](https://microsoft.github.io/monaco-editor/)

### Use of AI

AI tools (Claude by Anthropic and Gemini) were used as an assistant during this project for the following tasks:

- **Debugging & auditing**: Diagnosing logger initialization and metric recording bugs, auditing the codebase against the subject requirements, and identifying sandbox limit, error-propagation, and git-hygiene issues.
- **Instrumentation & integration**: Wiring Pyroscope continuous profiling (`pyroscope-go`, `otel-profiling-go`), Deep IPFS Kubo OTLP tracing configuration, and Kubernetes monitoring manifests/dashboards.
- **Learning & verification**: Understanding `kind` vs. `minikube`/`k3s`, IPFS NAT/DHT propagation behavior, and creating test cases for failure stages.

All AI-assisted changes were reviewed, verified, and adapted by the project author, who remains fully responsible for the architecture and implementation.
