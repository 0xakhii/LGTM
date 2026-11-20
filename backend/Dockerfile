# syntax=docker/dockerfile:1

# ---- Build the Go server ----
FROM golang:1.23-bookworm AS builder
ENV GOTOOLCHAIN=local
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -mod=readonly -trimpath -ldflags="-s -w" -o /out/server .

# ---- Runtime image with WASM toolchains ----
# Keep on Go 1.23: TinyGo 0.35 supports Go 1.19 to 1.23 only.
FROM golang:1.23-bookworm

ENV GOTOOLCHAIN=local \
    GOPROXY=off \
    CGO_ENABLED=0 \
    GOCACHE=/tmp/go-cache \
    RUSTUP_HOME=/opt/rustup \
    CARGO_HOME=/opt/cargo \
    PATH=/opt/cargo/bin:/opt/wasi-sdk/bin:${PATH}

RUN apt-get update && apt-get install -y --no-install-recommends curl ca-certificates \
    && rm -rf /var/lib/apt/lists/*

# wasi-sdk: clang + libc for C. The asset name uses x86_64 / arm64.
RUN set -eux; \
    case "$(dpkg --print-architecture)" in amd64) A=x86_64;; arm64) A=arm64;; esac; \
    curl -fsSL "https://github.com/WebAssembly/wasi-sdk/releases/download/wasi-sdk-24/wasi-sdk-24.0-${A}-linux.tar.gz" | tar -xz -C /opt; \
    mv "/opt/wasi-sdk-24.0-${A}-linux" /opt/wasi-sdk

# Rust with the WASI target only
RUN curl --proto '=https' --tlsv1.2 -fsSL https://sh.rustup.rs | sh -s -- -y --no-modify-path \
    --profile minimal --default-toolchain stable --target wasm32-wasip1

# Python 3.12 WASI runtime. The server executes this module with wazero;
# Python never runs as a native host process.
RUN set -eux; \
    mkdir -p /opt/wasm-runtimes; \
    curl -fsSL "https://github.com/vmware-labs/webassembly-language-runtimes/releases/download/python%2F3.12.0%2B20231211-040d5a6/python-3.12.0-wasi-sdk-20.0.tar.gz" | tar -xz -C /tmp; \
    cp /tmp/bin/python-3.12.0.wasm /opt/wasm-runtimes/python.wasm; \
    cp -a /tmp/usr /opt/wasm-runtimes/; \
    rm -rf /tmp/bin /tmp/usr

# TinyGo
RUN set -eux; A="$(dpkg --print-architecture)"; \
    curl -fsSL -o /tmp/tinygo.deb "https://github.com/tinygo-org/tinygo/releases/download/v0.35.0/tinygo_0.35.0_${A}.deb"; \
    apt-get update && apt-get install -y --no-install-recommends /tmp/tinygo.deb; \
    rm -rf /tmp/tinygo.deb /var/lib/apt/lists/*

# Unprivileged user for the server and every compiler it launches
RUN useradd --uid 10001 --create-home --shell /usr/sbin/nologin runner

COPY --from=builder /out/server /app/server
USER runner
WORKDIR /app
EXPOSE 8080
CMD ["/app/server"]