# ---- Build stage ----
FROM golang:1.23-bookworm AS builder

WORKDIR /app

# Copy Go module files and source
COPY go.mod go.sum* ./
COPY . .

# Download dependencies and compile the Go backend server
RUN go mod tidy && CGO_ENABLED=0 GOOS=linux go build -o /app/server .

# ---- Runtime stage (with WASM toolchains) ----
FROM golang:1.23-bookworm

# Install build tools, lld, python3, and utilities
RUN apt-get update && apt-get install -y --no-install-recommends \
    curl \
    wget \
    ca-certificates \
    build-essential \
    lld \
    python3 \
    && rm -rf /var/lib/apt/lists/*

# Install wasi-sdk (provides clang for C and clang++ with libc++ for C++)
RUN WASI_SDK_VER=24 && \
    ARCH=$(uname -m) && \
    wget -q "https://github.com/WebAssembly/wasi-sdk/releases/download/wasi-sdk-${WASI_SDK_VER}/wasi-sdk-${WASI_SDK_VER}.0-${ARCH}-linux.tar.gz" && \
    tar -xzf "wasi-sdk-${WASI_SDK_VER}.0-${ARCH}-linux.tar.gz" && \
    mv "wasi-sdk-${WASI_SDK_VER}.0-${ARCH}-linux" /opt/wasi-sdk && \
    rm "wasi-sdk-${WASI_SDK_VER}.0-${ARCH}-linux.tar.gz" && \
    ln -s /opt/wasi-sdk/bin/* /usr/local/bin/
ENV PATH="/opt/wasi-sdk/bin:${PATH}"

# Install Rust toolchain with wasm32-wasip1 and wasm32-wasi targets
RUN curl --proto '=https' --tlsv1.2 -sSf https://sh.rustup.rs | sh -s -- -y \
    --profile minimal \
    --default-toolchain stable \
    --target wasm32-wasip1,wasm32-wasi
ENV PATH="/root/.cargo/bin:${PATH}"

# Install TinyGo for compiling Go to WASI
RUN ARCH=$(dpkg --print-architecture) && \
    wget -q "https://github.com/tinygo-org/tinygo/releases/download/v0.35.0/tinygo_0.35.0_${ARCH}.deb" && \
    dpkg -i "tinygo_0.35.0_${ARCH}.deb" && \
    rm "tinygo_0.35.0_${ARCH}.deb"

# Install CPython WASI runtime (falls back to native python3 if unavailable)
RUN mkdir -p /opt/wasm-runtimes && \
    ( curl -sSLf "https://github.com/vmware-labs/webassembly-language-runtimes/releases/download/python%2F3.12.0%2B20231211-040d5a6/python-3.12.0%2B20231211-040d5a6.tar.gz" -o /tmp/python-wasi.tar.gz && \
      tar -xzf /tmp/python-wasi.tar.gz -C /opt/wasm-runtimes/ && \
      ( [ -f /opt/wasm-runtimes/bin/python.wasm ] && cp /opt/wasm-runtimes/bin/python.wasm /opt/wasm-runtimes/python.wasm || \
        find /opt/wasm-runtimes -type f -name "*.wasm" -exec cp {} /opt/wasm-runtimes/python.wasm \; ) && \
      rm -f /tmp/python-wasi.tar.gz ) || true

WORKDIR /app

# Copy backend binary from builder
COPY --from=builder /app/server .

EXPOSE 8080

CMD ["./server"]
