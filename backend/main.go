package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
	otelpyroscope "github.com/grafana/otel-profiling-go"
	pyroscope "github.com/grafana/pyroscope-go"
	promclient "github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/imports/wasi_snapshot_preview1"
	"github.com/tetratelabs/wazero/sys"
	"go.opentelemetry.io/contrib/instrumentation/github.com/gin-gonic/gin/otelgin"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	"go.opentelemetry.io/otel/exporters/prometheus"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.21.0"
	"go.opentelemetry.io/otel/trace"
)

var (
	errSnippetNotFound = errors.New("snippet not found")
	errSnippetInvalid  = errors.New("invalid shared snippet")
	errIPFSUnavailable = errors.New("IPFS service unavailable")
	errIPFSTimeout     = errors.New("IPFS request timed out")

	tracer trace.Tracer
	meter  metric.Meter

	// Metrics counters and histograms
	executionsTotal        metric.Int64Counter
	executionsSuccessTotal metric.Int64Counter
	executionsFailedTotal  metric.Int64Counter
	executionDuration      metric.Float64Histogram
	compileDuration        metric.Float64Histogram
	wasmDuration           metric.Float64Histogram
	ipfsDuration           metric.Float64Histogram
	propagationDuration    metric.Float64Histogram

	// Structured JSON logger
	slogLogger *slog.Logger
)

// ===================== Data types =====================

type Language struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	MonacoID string `json:"monacoId"`
	FileName string `json:"fileName"`
	Example  string `json:"example"`
}

type RunRequest struct {
	Language string `json:"language" binding:"required"`
	Code     string `json:"code" binding:"required"`
}

type RunError struct {
	Stage   string `json:"stage"`
	Message string `json:"message"`
	Line    *int   `json:"line,omitempty"`
}

type Timings struct {
	CompileMs     *float64 `json:"compileMs"`
	RunMs         float64  `json:"runMs"`
	IpfsMs        float64  `json:"ipfsMs"`
	PropagationMs *float64 `json:"propagationMs,omitempty"`
}

type RunResult struct {
	OK       bool      `json:"ok"`
	Stdout   string    `json:"stdout"`
	Stderr   string    `json:"stderr"`
	ExitCode int       `json:"exitCode"`
	Error    *RunError `json:"error,omitempty"`
	Timings  Timings   `json:"timings"`
	CID      string    `json:"cid,omitempty"`
	TraceID  string    `json:"traceId,omitempty"`
	CodeHash string    `json:"codeHash,omitempty"`
}

type SharedSnippet struct {
	Language string `json:"language" binding:"required"`
	FileName string `json:"fileName" binding:"required"`
	Code     string `json:"code" binding:"required"`
}

// ===================== Languages =====================

var languages = []Language{
	{
		ID:       "go",
		Label:    "Go",
		MonacoID: "go",
		FileName: "main.go",
		Example: `package main

import "fmt"

func main() {
	fmt.Println("Hello from WebAssembly with Go!")
	for i := 1; i <= 5; i++ {
		fmt.Printf("%d squared is %d\n", i, i*i)
	}
}
`,
	},
	{
		ID:       "rust",
		Label:    "Rust",
		MonacoID: "rust",
		FileName: "main.rs",
		Example: `fn main() {
    println!("Hello from WebAssembly with Rust!");
    for i in 1..=5 {
        println!("{} squared is {}", i, i * i);
    }
}
`,
	},
	{
		ID:       "c",
		Label:    "C",
		MonacoID: "c",
		FileName: "main.c",
		Example: `#include <stdio.h>

int main(void) {
    printf("Hello from WebAssembly with C!\n");
    for (int i = 1; i <= 5; i++) {
        printf("%d squared is %d\n", i, i * i);
    }
    return 0;
}
`,
	},
	{
		ID:       "cpp",
		Label:    "C++",
		MonacoID: "cpp",
		FileName: "main.cpp",
		Example: `#include <iostream>
#include <vector>

int main() {
    std::cout << "Hello from WebAssembly with C++!" << std::endl;
    std::vector<int> numbers = {1, 2, 3, 4, 5};
    for (int n : numbers) {
        std::cout << n << " squared is " << (n * n) << std::endl;
    }
    return 0;
}
`,
	},
	{
		ID:       "python",
		Label:    "Python",
		MonacoID: "python",
		FileName: "main.py",
		Example: `def main():
    print("Hello from WebAssembly with Python!")
    for i in range(1, 6):
        print(f"{i} squared is {i * i}")

if __name__ == "__main__":
    main()
`,
	},
}

// ===================== Compiler configs =====================

type compiler struct {
	fileName string
	getCmd   func(dir string) ([]string, []string, error)
	setup    func(dir string) error
}

var compilers = map[string]compiler{
	"go": {
		fileName: "main.go",
		setup: func(dir string) error {
			return os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module playground\n\ngo 1.22\n"), 0644)
		},
		getCmd: func(dir string) ([]string, []string, error) {
			if _, err := exec.LookPath("tinygo"); err == nil {
				return []string{"tinygo", "build", "-target=wasi", "-o", "module.wasm", "."}, nil, nil
			}
			if _, err := exec.LookPath("go"); err == nil {
				return []string{"go", "build", "-o", "module.wasm", "."},
					append(os.Environ(), "GOOS=wasip1", "GOARCH=wasm"), nil
			}
			return nil, nil, errors.New("neither tinygo nor go compiler found")
		},
	},
	"rust": {
		fileName: "main.rs",
		getCmd: func(dir string) ([]string, []string, error) {
			if _, err := exec.LookPath("rustc"); err == nil {
				return []string{"rustc", "--target", "wasm32-wasip1", "-O", "-o", "module.wasm", "main.rs"}, nil, nil
			}
			return nil, nil, errors.New("rustc compiler not found")
		},
	},
	"c": {
		fileName: "main.c",
		getCmd: func(dir string) ([]string, []string, error) {
			if _, err := os.Stat("/opt/wasi-sdk/bin/clang"); err == nil {
				return []string{"/opt/wasi-sdk/bin/clang", "-O2", "-o", "module.wasm", "main.c"}, nil, nil
			}
			if _, err := exec.LookPath("clang"); err == nil {
				if _, err := os.Stat("/usr/share/wasi-sysroot"); err == nil {
					return []string{"clang", "--target=wasm32-wasi", "--sysroot=/usr/share/wasi-sysroot", "-O2", "-o", "module.wasm", "main.c"}, nil, nil
				}
				return []string{"clang", "--target=wasm32-wasip1", "-O2", "-o", "module.wasm", "main.c"}, nil, nil
			}
			return nil, nil, errors.New("clang compiler for C/WASM not found")
		},
	},
	"cpp": {
		fileName: "main.cpp",
		getCmd: func(dir string) ([]string, []string, error) {
			if _, err := os.Stat("/opt/wasi-sdk/bin/clang++"); err == nil {
				return []string{"/opt/wasi-sdk/bin/clang++", "-O2", "-fno-exceptions", "-o", "module.wasm", "main.cpp"}, nil, nil
			}
			if _, err := exec.LookPath("clang++"); err == nil {
				if _, err := os.Stat("/usr/share/wasi-sysroot"); err == nil {
					return []string{"clang++", "--target=wasm32-wasi", "--sysroot=/usr/share/wasi-sysroot", "-O2", "-fno-exceptions", "-o", "module.wasm", "main.cpp"}, nil, nil
				}
				return []string{"clang++", "--target=wasm32-wasip1", "-O2", "-fno-exceptions", "-o", "module.wasm", "main.cpp"}, nil, nil
			}
			return nil, nil, errors.New("clang++ compiler for C++/WASM not found")
		},
	},
	"python": {
		fileName: "main.py",
		getCmd: func(dir string) ([]string, []string, error) {
			// Python is run by the prebuilt WASI interpreter in the execution phase.
			if _, err := os.Stat("/opt/wasm-runtimes/python.wasm"); err != nil {
				return nil, nil, errors.New("Python WASI runtime not found")
			}
			return nil, nil, nil
		},
	},
}

// ===================== Security limits & caches =====================

const (
	maxTimeout        = 5 * time.Second
	maxCompileTimeout = 20 * time.Second
	maxMemoryPages    = 160       // 160 × 64 KiB = 10 MiB (compiled WASM languages)
	pythonMemoryPages = 2048      // 2048 × 64 KiB = 128 MiB (CPython WASI interpreter)
	maxOutputBytes    = 10 * 1024 // 10 KiB combined stdout + stderr
	maxCodeBytes      = 64 * 1024 // 64 KiB max request source code
)

var (
	ipfsHTTPClient       = &http.Client{Timeout: 10 * time.Second}
	wasmCompilationCache = wazero.NewCompilationCache()

	pythonWASMOnce sync.Once
	pythonWASMData []byte
	pythonWASMErr  error
)

func loadPythonWASM() ([]byte, error) {
	pythonWASMOnce.Do(func() {
		b, err := os.ReadFile("/opt/wasm-runtimes/python.wasm")
		if err != nil {
			pythonWASMErr = fmt.Errorf("Python WASI runtime is not installed: %w", err)
			return
		}
		if len(b) < 4 || string(b[:4]) != "\x00asm" {
			pythonWASMErr = errors.New("invalid Python WASI runtime")
			return
		}
		pythonWASMData = b
	})
	return pythonWASMData, pythonWASMErr
}

// ===================== sharedOutputBudget & limitedWriter =====================

type sharedOutputBudget struct {
	mu       sync.Mutex
	limit    int
	written  int
	exceeded atomic.Bool
	onExceed context.CancelFunc
}

type limitedWriter struct {
	buf    bytes.Buffer
	budget *sharedOutputBudget
}

func (w *limitedWriter) Write(p []byte) (int, error) {
	w.budget.mu.Lock()
	defer w.budget.mu.Unlock()

	remaining := w.budget.limit - w.budget.written
	if remaining <= 0 {
		if !w.budget.exceeded.Swap(true) && w.budget.onExceed != nil {
			w.budget.onExceed()
		}
		return len(p), nil
	}
	if len(p) > remaining {
		w.buf.Write(p[:remaining])
		w.budget.written += remaining
		if !w.budget.exceeded.Swap(true) && w.budget.onExceed != nil {
			w.budget.onExceed()
		}
		return len(p), nil
	}
	n, err := w.buf.Write(p)
	w.budget.written += n
	return n, err
}

// ===================== Correlated Logging =====================

func initLogger() {
	jsonHandler := slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
		Level: slog.LevelInfo,
	})
	slogLogger = slog.New(jsonHandler)
}

func getTraceAndSpanID(ctx context.Context) (string, string) {
	span := trace.SpanFromContext(ctx)
	if span != nil && span.SpanContext().IsValid() {
		return span.SpanContext().TraceID().String(), span.SpanContext().SpanID().String()
	}
	return "", ""
}

func logInfo(ctx context.Context, msg string, args ...any) {
	traceID, spanID := getTraceAndSpanID(ctx)
	allArgs := append([]any{
		slog.String("trace_id", traceID),
		slog.String("span_id", spanID),
	}, args...)
	slogLogger.InfoContext(ctx, msg, allArgs...)
}

func logWarn(ctx context.Context, msg string, args ...any) {
	traceID, spanID := getTraceAndSpanID(ctx)
	allArgs := append([]any{
		slog.String("trace_id", traceID),
		slog.String("span_id", spanID),
	}, args...)
	slogLogger.WarnContext(ctx, msg, allArgs...)
}

func logError(ctx context.Context, msg string, args ...any) {
	traceID, spanID := getTraceAndSpanID(ctx)
	allArgs := append([]any{
		slog.String("trace_id", traceID),
		slog.String("span_id", spanID),
	}, args...)
	slogLogger.ErrorContext(ctx, msg, allArgs...)
}

func jsonLoggerMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		c.Next()
		latency := time.Since(start)
		status := c.Writer.Status()

		traceID, spanID := getTraceAndSpanID(c.Request.Context())
		level := slog.LevelInfo
		if status >= 500 {
			level = slog.LevelError
		} else if status >= 400 {
			level = slog.LevelWarn
		}

		slogLogger.Log(c.Request.Context(), level, "HTTP request",
			slog.String("trace_id", traceID),
			slog.String("span_id", spanID),
			slog.String("method", c.Request.Method),
			slog.String("path", c.Request.URL.Path),
			slog.Int("status", status),
			slog.Int64("latency_ms", latency.Milliseconds()),
			slog.String("client_ip", c.ClientIP()),
		)
	}
}

// ===================== OpenTelemetry Metrics & Tracing =====================

func getOtelResource() *resource.Resource {
	res, err := resource.New(
		context.Background(),
		resource.WithAttributes(
			semconv.ServiceNameKey.String("lgtm-backend"),
			semconv.ServiceVersionKey.String("1.0.0"),
		),
	)
	if err != nil {
		return resource.Default()
	}
	return res
}

func initProfiler() func() {
	addr := os.Getenv("PYROSCOPE_SERVER_ADDRESS")
	if addr == "" {
		addr = "http://pyroscope:4040"
	}
	if addr == "disabled" {
		return func() {}
	}
	p, err := pyroscope.Start(pyroscope.Config{
		ApplicationName: "lgtm-backend",
		ServerAddress:   addr,
		ProfileTypes: []pyroscope.ProfileType{
			pyroscope.ProfileCPU,
			pyroscope.ProfileAllocObjects,
			pyroscope.ProfileAllocSpace,
			pyroscope.ProfileInuseObjects,
			pyroscope.ProfileInuseSpace,
			pyroscope.ProfileGoroutines,
		},
	})
	if err != nil {
		slogLogger.Warn("Pyroscope profiling init failed", slog.String("error", err.Error()))
		return func() {}
	}
	return func() {
		_ = p.Stop()
	}
}

func initTracer(ctx context.Context) (func(), error) {
	endpoint := os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT")
	if endpoint == "" {
		endpoint = "localhost:4317"
	}
	endpoint = strings.TrimPrefix(endpoint, "http://")
	endpoint = strings.TrimPrefix(endpoint, "https://")

	exporter, err := otlptracegrpc.New(ctx,
		otlptracegrpc.WithInsecure(),
		otlptracegrpc.WithEndpoint(endpoint),
	)
	if err != nil {
		return func() {}, err
	}

	tp := sdktrace.NewTracerProvider(
		sdktrace.WithBatcher(exporter),
		sdktrace.WithResource(getOtelResource()),
	)
	wrappedTP := otelpyroscope.NewTracerProvider(tp)
	otel.SetTracerProvider(wrappedTP)
	otel.SetTextMapPropagator(propagation.TraceContext{})
	tracer = wrappedTP.Tracer("lgtm-backend")

	return func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = tp.Shutdown(shutdownCtx)
	}, nil
}

func initMetrics() error {
	exporter, err := prometheus.New(prometheus.WithoutUnits(), prometheus.WithoutScopeInfo())
	if err != nil {
		return fmt.Errorf("failed to initialize prometheus exporter: %w", err)
	}

	meterProvider := sdkmetric.NewMeterProvider(
		sdkmetric.WithReader(exporter),
		sdkmetric.WithResource(getOtelResource()),
	)
	otel.SetMeterProvider(meterProvider)
	meter = meterProvider.Meter("lgtm-backend")

	var errMetric error
	executionsTotal, errMetric = meter.Int64Counter(
		"executions_total",
		metric.WithDescription("Total number of code executions"),
		metric.WithUnit("{execution}"),
	)
	if errMetric != nil {
		return errMetric
	}

	executionsSuccessTotal, errMetric = meter.Int64Counter(
		"executions_success_total",
		metric.WithDescription("Total number of successful code executions"),
		metric.WithUnit("{execution}"),
	)
	if errMetric != nil {
		return errMetric
	}

	executionsFailedTotal, errMetric = meter.Int64Counter(
		"executions_failed_total",
		metric.WithDescription("Total number of failed code executions"),
		metric.WithUnit("{execution}"),
	)
	if errMetric != nil {
		return errMetric
	}

	executionDuration, errMetric = meter.Float64Histogram(
		"execution_duration_ms",
		metric.WithDescription("Total duration of code execution request in milliseconds"),
		metric.WithUnit("ms"),
		metric.WithExplicitBucketBoundaries(10, 25, 50, 100, 250, 500, 1000, 2500, 5000, 10000, 20000),
	)
	if errMetric != nil {
		return errMetric
	}

	compileDuration, errMetric = meter.Float64Histogram(
		"compile_duration_ms",
		metric.WithDescription("WASM compilation duration in milliseconds"),
		metric.WithUnit("ms"),
		metric.WithExplicitBucketBoundaries(10, 25, 50, 100, 250, 500, 1000, 2500, 5000, 10000, 20000),
	)
	if errMetric != nil {
		return errMetric
	}

	wasmDuration, errMetric = meter.Float64Histogram(
		"wasm_execution_duration_ms",
		metric.WithDescription("WASM runtime execution duration in milliseconds"),
		metric.WithUnit("ms"),
		metric.WithExplicitBucketBoundaries(1, 5, 10, 25, 50, 100, 250, 500, 1000, 2500, 5000),
	)
	if errMetric != nil {
		return errMetric
	}

	ipfsDuration, errMetric = meter.Float64Histogram(
		"ipfs_upload_duration_ms",
		metric.WithDescription("IPFS directory upload duration in milliseconds"),
		metric.WithUnit("ms"),
		metric.WithExplicitBucketBoundaries(10, 25, 50, 100, 250, 500, 1000, 2500, 5000),
	)
	if errMetric != nil {
		return errMetric
	}

	propagationDuration, errMetric = meter.Float64Histogram(
		"ipfs_propagation_duration_ms",
		metric.WithDescription("IPFS network propagation duration in milliseconds"),
		metric.WithUnit("ms"),
		metric.WithExplicitBucketBoundaries(50, 100, 250, 500, 1000, 2500, 5000, 10000),
	)
	return errMetric
}

func recordExecutionMetrics(ctx context.Context, lang string, ok bool, stage string, totalMs float64, res RunResult) {
	if executionsTotal == nil {
		return
	}

	langAttr := attribute.String("language", lang)

	if ok {
		statusAttr := attribute.String("status", "success")
		executionsTotal.Add(ctx, 1, metric.WithAttributes(langAttr, statusAttr))
		executionsSuccessTotal.Add(ctx, 1, metric.WithAttributes(langAttr))
		executionDuration.Record(ctx, totalMs, metric.WithAttributes(langAttr, statusAttr))
	} else {
		statusAttr := attribute.String("status", "failed")
		stageAttr := attribute.String("stage", stage)
		executionsTotal.Add(ctx, 1, metric.WithAttributes(langAttr, statusAttr, stageAttr))
		executionsFailedTotal.Add(ctx, 1, metric.WithAttributes(langAttr, stageAttr))
		executionDuration.Record(ctx, totalMs, metric.WithAttributes(langAttr, statusAttr, stageAttr))
	}

	if res.Timings.CompileMs != nil {
		compileDuration.Record(ctx, *res.Timings.CompileMs, metric.WithAttributes(langAttr))
	}
	if res.Timings.RunMs > 0 {
		wasmDuration.Record(ctx, res.Timings.RunMs, metric.WithAttributes(langAttr))
	}
	if res.Timings.IpfsMs > 0 {
		ipfsDuration.Record(ctx, res.Timings.IpfsMs, metric.WithAttributes(langAttr))
	}
	if res.Timings.PropagationMs != nil {
		propagationDuration.Record(ctx, *res.Timings.PropagationMs, metric.WithAttributes(langAttr))
	}
}

// ===================== WASM execution =====================

type wasmResult struct {
	stdout   string
	stderr   string
	exitCode int
	exceeded bool
	err      error
}

// executeWASM runs a compiled WASM module inside a WASI sandbox.
//
// Security enforced by wazero + WASI:
//   - No filesystem access  (no WithFSConfig)
//   - No network access     (WASI has no socket API)
//   - Memory capped at memoryPages * 64 KiB (WithMemoryLimitPages)
//   - Time capped at 5 s    (context deadline + WithCloseOnContextDone)
//   - Output capped at 10 KiB combined stdout+stderr (sharedOutputBudget)
func executeWASM(ctx context.Context, wasmBytes []byte, args []string, stdin []byte, fsConfig wazero.FSConfig, memoryPages uint32, onOutputExceed context.CancelFunc) wasmResult {
	ctx, span := tracer.Start(ctx, "wasm.execute", trace.WithAttributes(
		attribute.Int("wasm.memory_limit_pages", int(memoryPages)),
		attribute.Int("wasm.output_limit_bytes", maxOutputBytes),
	))
	defer span.End()

	logInfo(ctx, "Starting WASM execution",
		slog.Int("memory_limit_pages", int(memoryPages)),
		slog.Int("output_limit_bytes", maxOutputBytes),
	)

	cfg := wazero.NewRuntimeConfig().
		WithCompilationCache(wasmCompilationCache).
		WithCloseOnContextDone(true).
		WithMemoryLimitPages(memoryPages)

	rt := wazero.NewRuntimeWithConfig(ctx, cfg)
	defer rt.Close(context.Background())

	wasi_snapshot_preview1.MustInstantiate(ctx, rt)

	budget := &sharedOutputBudget{limit: maxOutputBytes, onExceed: onOutputExceed}
	stdoutW := &limitedWriter{budget: budget}
	stderrW := &limitedWriter{budget: budget}

	if len(args) == 0 {
		args = []string{"module.wasm"}
	}

	modCfg := wazero.NewModuleConfig().
		WithStdout(stdoutW).
		WithStderr(stderrW).
		WithArgs(args...).
		WithSysNanosleep().
		WithSysWalltime().
		WithSysNanotime()

	if len(stdin) > 0 {
		modCfg = modCfg.WithStdin(bytes.NewReader(stdin))
	}

	if fsConfig != nil {
		modCfg = modCfg.WithFSConfig(fsConfig)
	}

	compiled, err := rt.CompileModule(ctx, wasmBytes)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		logError(ctx, "WASM module compilation failed", slog.String("error", err.Error()))
		return wasmResult{err: err, exitCode: 1}
	}

	_, err = rt.InstantiateModule(ctx, compiled, modCfg)

	exitCode := 0
	if err != nil {
		var exitErr *sys.ExitError
		if errors.As(err, &exitErr) {
			exitCode = int(exitErr.ExitCode())
			if exitCode == 0 {
				err = nil
			}
		}
	}

	exceeded := budget.exceeded.Load()
	span.SetAttributes(
		attribute.Int("wasm.exit_code", exitCode),
		attribute.Bool("wasm.output_exceeded", exceeded),
	)
	if exceeded {
		span.SetStatus(codes.Error, "Output limit exceeded")
		logWarn(ctx, "WASM execution stopped: output limit exceeded",
			slog.Int("stdout_bytes", stdoutW.buf.Len()),
			slog.Int("stderr_bytes", stderrW.buf.Len()),
		)
	} else if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		logError(ctx, "WASM execution failed",
			slog.Int("exit_code", exitCode),
			slog.String("error", err.Error()),
		)
	} else {
		logInfo(ctx, "WASM execution succeeded",
			slog.Int("exit_code", exitCode),
			slog.Int("stdout_bytes", stdoutW.buf.Len()),
			slog.Int("stderr_bytes", stderrW.buf.Len()),
		)
	}

	return wasmResult{
		stdout:   stdoutW.buf.String(),
		stderr:   stderrW.buf.String(),
		exitCode: exitCode,
		exceeded: exceeded,
		err:      err,
	}
}

// ===================== Snippet Sharing =====================

func shareSnippet(c *gin.Context) {
	var snippet SharedSnippet
	if err := c.ShouldBindJSON(&snippet); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid JSON snippet payload"})
		return
	}
	if snippet.Language == "" || snippet.FileName == "" {
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": "snippet language and filename are required"})
		return
	}
	if snippet.Code == "" {
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": "snippet code cannot be empty"})
		return
	}
	if len([]byte(snippet.Code)) > 64*1024 {
		c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "snippet exceeds 64 KB"})
		return
	}

	payload, err := json.Marshal(snippet)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not encode snippet"})
		return
	}

	cid, err := uploadSnippetToIPFS(c.Request.Context(), payload)
	if err != nil {
		writeSnippetUpstreamError(c, err)
		return
	}

	hash := fmt.Sprintf("%x", sha256.Sum256(payload))[:12]
	if err := storeSnippetInMFS(c.Request.Context(), hash, payload); err != nil {
		writeSnippetUpstreamError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"key": hash, "cid": cid})
}

func getSnippet(c *gin.Context) {
	key := c.Param("cid")
	if key == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "missing share key"})
		return
	}
	if len(key) == 12 {
		if !regexp.MustCompile(`^[0-9a-fA-F]{12}$`).MatchString(key) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "share key must be 12 hexadecimal characters"})
			return
		}
		key = strings.ToLower(key)
	} else if len(key) < 10 || len(key) > 128 || !regexp.MustCompile(`^[A-Za-z0-9]+$`).MatchString(key) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid share key format"})
		return
	}

	payload, err := downloadSnippetFromIPFS(c.Request.Context(), key)
	if errors.Is(err, errSnippetNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "shared snippet does not exist or the link is invalid"})
		return
	}
	if err != nil {
		writeSnippetUpstreamError(c, err)
		return
	}

	var snippet SharedSnippet
	if err := json.Unmarshal(payload, &snippet); err != nil || snippet.Language == "" || snippet.FileName == "" {
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": "shared snippet data is corrupted or invalid"})
		return
	}
	c.JSON(http.StatusOK, snippet)
}

func writeSnippetUpstreamError(c *gin.Context, err error) {
	if errors.Is(err, errIPFSTimeout) {
		c.JSON(http.StatusGatewayTimeout, gin.H{"error": "IPFS timed out while retrieving or storing the snippet"})
		return
	}
	c.JSON(http.StatusBadGateway, gin.H{"error": "IPFS could not complete the snippet operation"})
}

func uploadSnippetToIPFS(ctx context.Context, payload []byte) (string, error) {
	apiURL := ipfsAPIURL()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("file", "snippet.json")
	if err != nil {
		return "", fmt.Errorf("ipfs: create snippet part: %w", err)
	}
	if _, err := part.Write(payload); err != nil {
		return "", fmt.Errorf("ipfs: write snippet: %w", err)
	}
	writer.Close()

	uploadURL := apiURL + "/api/v0/add?pin=true&cid-version=1"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, uploadURL, &body)
	if err != nil {
		return "", fmt.Errorf("ipfs: create snippet request: %w", err)
	}
	req.Header.Set("Content-Type", writer.FormDataContentType())
	resp, err := ipfsHTTPClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("ipfs: request failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(resp.Body)
		return "", fmt.Errorf("ipfs: HTTP %d: %s", resp.StatusCode, string(respBody))
	}

	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("ipfs: read snippet response: %w", err)
	}

	var cid string
	for _, line := range bytes.Split(responseBody, []byte("\n")) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		var entry ipfsAddResponse
		if json.Unmarshal(line, &entry) == nil && entry.Hash != "" {
			cid = entry.Hash
		}
	}
	if cid == "" {
		return "", errors.New("ipfs: snippet CID missing from response")
	}
	return cid, nil
}

func storeSnippetInMFS(ctx context.Context, hash string, payload []byte) error {
	apiURL := ipfsAPIURL()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("file", "snippet.json")
	if err != nil {
		return fmt.Errorf("ipfs: create MFS part: %w", err)
	}
	if _, err := part.Write(payload); err != nil {
		return fmt.Errorf("ipfs: write MFS payload: %w", err)
	}
	writer.Close()

	path := "/shares/" + hash + ".json"
	writeURL := apiURL + "/api/v0/files/write?arg=" + url.QueryEscape(path) + "&create=true&parents=true&truncate=true"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, writeURL, &body)
	if err != nil {
		return fmt.Errorf("ipfs: create MFS request: %w", err)
	}
	req.Header.Set("Content-Type", writer.FormDataContentType())
	resp, err := ipfsHTTPClient.Do(req)
	if err != nil {
		return fmt.Errorf("ipfs: MFS write failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("ipfs: MFS HTTP %d: %s", resp.StatusCode, string(respBody))
	}
	return nil
}

func downloadSnippetFromIPFS(ctx context.Context, key string) ([]byte, error) {
	apiURL := ipfsAPIURL()

	if len(key) == 12 {
		matched, _ := regexp.MatchString(`^[0-9a-f]{12}$`, key)
		if matched {
			path := "/shares/" + key + ".json"
			readURL := apiURL + "/api/v0/files/read?arg=" + url.QueryEscape(path)
			payload, err := ipfsSnippetRequest(ctx, http.MethodPost, readURL, nil)
			if err == nil {
				return payload, nil
			}
			if !errors.Is(err, errIPFSUnavailable) && !errors.Is(err, errIPFSTimeout) {
				return nil, errSnippetNotFound
			}
			return nil, err
		}
	}

	// Backward compatibility for links created before short hashes.
	catURL := apiURL + "/api/v0/cat?arg=" + url.QueryEscape(key)
	return ipfsSnippetRequest(ctx, http.MethodPost, catURL, nil)
}

func ipfsSnippetRequest(ctx context.Context, method, requestURL string, body io.Reader) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, requestURL, body)
	if err != nil {
		return nil, fmt.Errorf("ipfs: create snippet request: %w", err)
	}
	resp, err := ipfsHTTPClient.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, errIPFSTimeout
		}
		return nil, fmt.Errorf("%w: %v", errIPFSUnavailable, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 16*1024))
		text := strings.ToLower(string(body))
		if resp.StatusCode == http.StatusNotFound || strings.Contains(text, "not found") || strings.Contains(text, "does not exist") || strings.Contains(text, "no link named") {
			return nil, errSnippetNotFound
		}
		if resp.StatusCode == http.StatusBadRequest {
			return nil, fmt.Errorf("ipfs rejected the snippet key: HTTP 400")
		}
		return nil, fmt.Errorf("%w: HTTP %d", errIPFSUnavailable, resp.StatusCode)
	}
	payload, err := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if err != nil {
		return nil, fmt.Errorf("ipfs: read snippet: %w", err)
	}
	return payload, nil
}

// ===================== IPFS =====================

// ipfsAPIURL returns the IPFS RPC API base URL.
func ipfsAPIURL() string {
	if u := os.Getenv("IPFS_API_URL"); u != "" {
		return strings.TrimRight(u, "/")
	}
	return "http://localhost:5001"
}

// ipfsAddResponse is a single line from the IPFS /api/v0/add NDJSON response.
type ipfsAddResponse struct {
	Name string `json:"Name"`
	Hash string `json:"Hash"`
	Size string `json:"Size"`
}

// uploadToIPFS packages the source code and output into an IPFS directory.
// It returns the directory CID on success.
func uploadToIPFS(ctx context.Context, fileName, code, output string) (string, error) {
	ctx, span := tracer.Start(ctx, "ipfs.upload", trace.WithAttributes(
		attribute.String("ipfs.source_file", fileName),
	))
	defer span.End()

	logInfo(ctx, "Starting IPFS directory packaging and upload",
		slog.String("file_name", fileName),
		slog.Int("code_bytes", len(code)),
		slog.Int("output_bytes", len(output)),
	)

	apiURL := ipfsAPIURL()

	// Build multipart form: two files wrapped in a directory.
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)

	// Source code file
	srcPart, err := writer.CreateFormFile("file", fileName)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		logError(ctx, "Failed to create IPFS source part", slog.String("error", err.Error()))
		return "", fmt.Errorf("ipfs: create source part: %w", err)
	}
	if _, err := io.WriteString(srcPart, code); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		logError(ctx, "Failed to write IPFS source", slog.String("error", err.Error()))
		return "", fmt.Errorf("ipfs: write source: %w", err)
	}

	// Output file
	outPart, err := writer.CreateFormFile("file", "output.txt")
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		logError(ctx, "Failed to create IPFS output part", slog.String("error", err.Error()))
		return "", fmt.Errorf("ipfs: create output part: %w", err)
	}
	if _, err := io.WriteString(outPart, output); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		logError(ctx, "Failed to write IPFS output", slog.String("error", err.Error()))
		return "", fmt.Errorf("ipfs: write output: %w", err)
	}
	writer.Close()

	// POST to IPFS API with wrap-with-directory=true
	uploadURL := apiURL + "/api/v0/add?wrap-with-directory=true&pin=true"
	req, err := http.NewRequestWithContext(ctx, "POST", uploadURL, &body)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		logError(ctx, "Failed to create IPFS request", slog.String("error", err.Error()))
		return "", fmt.Errorf("ipfs: create request: %w", err)
	}
	req.Header.Set("Content-Type", writer.FormDataContentType())
	otel.GetTextMapPropagator().Inject(ctx, propagation.HeaderCarrier(req.Header))

	resp, err := ipfsHTTPClient.Do(req)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		logError(ctx, "IPFS upload HTTP request failed", slog.String("error", err.Error()))
		return "", fmt.Errorf("ipfs: request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(resp.Body)
		errMsg := fmt.Sprintf("ipfs: HTTP %d: %s", resp.StatusCode, string(respBody))
		span.RecordError(errors.New(errMsg))
		span.SetStatus(codes.Error, errMsg)
		logError(ctx, "IPFS upload returned non-200 status", slog.Int("status", resp.StatusCode), slog.String("error", errMsg))
		return "", errors.New(errMsg)
	}

	// Parse NDJSON response: each line is a file, the last line (Name="") is the directory.
	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		logError(ctx, "Failed to read IPFS response body", slog.String("error", err.Error()))
		return "", fmt.Errorf("ipfs: read response: %w", err)
	}

	var dirCID string
	for _, line := range bytes.Split(respBody, []byte("\n")) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		var entry ipfsAddResponse
		if err := json.Unmarshal(line, &entry); err != nil {
			continue
		}
		// The directory entry has an empty Name.
		if entry.Name == "" {
			dirCID = entry.Hash
		}
	}

	if dirCID == "" {
		err := errors.New("ipfs: no directory CID in response")
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		logError(ctx, "IPFS response missing directory CID")
		return "", err
	}

	span.SetAttributes(
		attribute.String("ipfs.cid", dirCID),
		attribute.Int("ipfs.response_lines", len(bytes.Split(respBody, []byte("\n")))),
	)
	logInfo(ctx, "IPFS directory upload succeeded", slog.String("cid", dirCID))

	return dirCID, nil
}

// verifyIPFSPropagation announces the CID to the IPFS DHT / network routing
// and measures how long network propagation takes.
// Deep IPFS integration: links Kubo's internal DHT/routing spans into this trace.
func verifyIPFSPropagation(ctx context.Context, cid string) *float64 {
	ctx, span := tracer.Start(ctx, "ipfs.network_propagation", trace.WithAttributes(
		attribute.String("ipfs.cid", cid),
	))
	defer span.End()

	logInfo(ctx, "Verifying IPFS network propagation", slog.String("cid", cid))

	apiURL := ipfsAPIURL()
	propStart := time.Now()

	// 1. Announce to IPFS DHT / routing network
	announceURL := apiURL + "/api/v0/routing/provide?arg=" + cid
	annCtx, annCancel := context.WithTimeout(ctx, 4*time.Second)
	defer annCancel()

	annReq, err := http.NewRequestWithContext(annCtx, "POST", announceURL, nil)
	if err == nil {
		otel.GetTextMapPropagator().Inject(annCtx, propagation.HeaderCarrier(annReq.Header))
		annResp, annErr := ipfsHTTPClient.Do(annReq)
		if annErr == nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(annResp.Body, 64*1024))
			annResp.Body.Close()
			if annResp.StatusCode == http.StatusOK {
				span.SetAttributes(attribute.Bool("ipfs.dht_announced", true))
			} else {
				span.SetAttributes(
					attribute.Bool("ipfs.dht_announced", false),
					attribute.Int("ipfs.dht_status_code", annResp.StatusCode),
				)
			}
		} else {
			span.SetAttributes(
				attribute.Bool("ipfs.dht_announced", false),
				attribute.String("ipfs.dht_error", annErr.Error()),
			)
		}
	}

	// 2. Query swarm peers count
	peerCount := 0
	peersReq, err := http.NewRequestWithContext(annCtx, "POST", apiURL+"/api/v0/swarm/peers", nil)
	if err == nil {
		otel.GetTextMapPropagator().Inject(annCtx, propagation.HeaderCarrier(peersReq.Header))
		if peersResp, err := ipfsHTTPClient.Do(peersReq); err == nil {
			var peersData struct {
				Peers []interface{} `json:"Peers"`
			}
			if err := json.NewDecoder(peersResp.Body).Decode(&peersData); err == nil {
				peerCount = len(peersData.Peers)
			}
			peersResp.Body.Close()
		}
	}

	propMs := elapsedMs(propStart)
	span.SetAttributes(
		attribute.Float64("ipfs.propagation_ms", propMs),
		attribute.Int("ipfs.swarm_peers", peerCount),
	)

	logInfo(ctx, "IPFS network propagation check completed",
		slog.String("cid", cid),
		slog.Float64("propagation_ms", propMs),
		slog.Int("swarm_peers", peerCount),
	)

	return &propMs
}

// ===================== Handlers =====================

func getLanguages(c *gin.Context) {
	c.JSON(http.StatusOK, languages)
}

func runUserCode(c *gin.Context) {
	ctx := c.Request.Context()

	var req RunRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	comp, ok := compilers[req.Language]
	if !ok {
		c.JSON(http.StatusBadRequest, gin.H{"error": "unsupported language"})
		return
	}

	if len([]byte(req.Code)) > maxCodeBytes {
		c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "code exceeds 64 KB limit"})
		return
	}

	// Code hash (first 8 bytes of SHA-256).
	hash := sha256.Sum256([]byte(req.Code))
	codeHash := hex.EncodeToString(hash[:8])

	// Trace ID: otelgin middleware extracted traceparent header
	span := trace.SpanFromContext(ctx)
	traceID := span.SpanContext().TraceID().String()
	if traceID == "" || traceID == "00000000000000000000000000000000" {
		if tp := c.GetHeader("traceparent"); tp != "" {
			parts := strings.Split(tp, "-")
			if len(parts) >= 2 {
				traceID = parts[1]
			}
		}
	}
	span.SetAttributes(
		attribute.String("run.language", req.Language),
		attribute.String("run.code_hash", codeHash),
	)

	result := RunResult{
		CodeHash: codeHash,
		TraceID:  traceID,
		Timings:  Timings{IpfsMs: 0},
	}
	start := time.Now()
	defer func() {
		stage := ""
		if result.Error != nil {
			stage = result.Error.Stage
		} else if !result.OK {
			stage = "internal"
		}
		recordExecutionMetrics(ctx, req.Language, result.OK, stage,
			elapsedMs(start), result)
	}()

	failInternal := func(msg string, err error) {
		if err != nil {
			span.RecordError(err)
			logError(ctx, msg, slog.String("error", err.Error()), slog.String("language", req.Language), slog.String("code_hash", codeHash))
		} else {
			logError(ctx, msg, slog.String("language", req.Language), slog.String("code_hash", codeHash))
		}
		span.SetStatus(codes.Error, msg)
		result.OK = false
		result.Error = &RunError{Stage: "internal", Message: msg}
		c.JSON(http.StatusInternalServerError, gin.H{"error": msg})
	}

	// ---- workspace ----
	dir, err := os.MkdirTemp("", "lgtm-*")
	if err != nil {
		failInternal("failed to create workspace", err)
		return
	}
	defer os.RemoveAll(dir)

	if err := os.WriteFile(filepath.Join(dir, comp.fileName), []byte(req.Code), 0644); err != nil {
		failInternal("failed to write source", err)
		return
	}

	if comp.setup != nil {
		if err := comp.setup(dir); err != nil {
			failInternal("setup failed", err)
			return
		}
	}

	compileCmd, extraEnv, err := comp.getCmd(dir)
	if err != nil {
		failInternal(err.Error(), err)
		return
	}

	// ---- compile to WASM (skipped for interpreted Python) ----
	if len(compileCmd) > 0 {
		compCtx, compSpan := tracer.Start(ctx, "compile.wasm", trace.WithAttributes(
			attribute.String("compile.language", req.Language),
			attribute.String("compile.target", "wasm32-wasi"),
		))
		logInfo(compCtx, "Starting WASM compilation",
			slog.String("language", req.Language),
			slog.String("code_hash", codeHash),
		)

		compileStart := time.Now()
		compTimeout, compCancel := context.WithTimeout(compCtx, maxCompileTimeout)

		cmd := exec.CommandContext(compTimeout, compileCmd[0], compileCmd[1:]...)
		cmd.Dir = dir
		if len(extraEnv) > 0 {
			cmd.Env = extraEnv
		}
		var compOutput bytes.Buffer
		cmd.Stdout = &compOutput
		cmd.Stderr = &compOutput

		if err := cmd.Run(); err != nil {
			compCancel()
			compileMs := elapsedMs(compileStart)
			result.Timings.CompileMs = &compileMs
			errMsg := limitStr(compOutput.String(), maxOutputBytes)
			if strings.TrimSpace(errMsg) == "" {
				errMsg = err.Error()
			}
			result.OK = false
			result.Stderr = errMsg
			result.ExitCode = getExitCode(err)

			stage := "compile"
			if compTimeout.Err() == context.DeadlineExceeded {
				stage = "timeout"
				errMsg = "Compilation timed out after 20 seconds."
			}

			result.Error = &RunError{
				Stage:   stage,
				Message: errMsg,
				Line:    parseErrorLine(errMsg, comp.fileName),
			}
			compSpan.RecordError(err)
			compSpan.SetStatus(codes.Error, errMsg)
			compSpan.SetAttributes(attribute.Float64("compile.duration_ms", compileMs))
			logError(compCtx, "WASM compilation failed",
				slog.String("language", req.Language),
				slog.String("code_hash", codeHash),
				slog.String("stage", stage),
				slog.String("error", errMsg),
				slog.Float64("duration_ms", compileMs),
			)
			compSpan.End()

			span.SetStatus(codes.Error, errMsg)
			c.JSON(http.StatusOK, result)
			return
		}
		compCancel()
		compileMs := elapsedMs(compileStart)
		result.Timings.CompileMs = &compileMs
		compSpan.SetAttributes(attribute.Float64("compile.duration_ms", compileMs))
		logInfo(compCtx, "WASM compilation succeeded",
			slog.String("language", req.Language),
			slog.String("code_hash", codeHash),
			slog.Float64("duration_ms", compileMs),
		)
		compSpan.End()
	}

	// ---- prepare or read compiled WASM ----
	var wasmBytes []byte
	var wasmArgs []string
	var wasmStdin []byte
	var fsCfg wazero.FSConfig
	memoryPages := uint32(maxMemoryPages)

	if req.Language == "python" {
		b, err := loadPythonWASM()
		if err != nil {
			failInternal(err.Error(), err)
			return
		}
		wasmBytes = b
		wasmArgs = []string{"python", "-c", req.Code}
		memoryPages = pythonMemoryPages
	} else {
		b, err := os.ReadFile(filepath.Join(dir, "module.wasm"))
		if err != nil {
			failInternal("failed to read compiled WASM module", err)
			return
		}
		if len(b) < 4 || string(b[:4]) != "\x00asm" {
			failInternal("invalid compiled WASM module", nil)
			return
		}

		wasmBytes = b
		wasmArgs = []string{"module.wasm"}
	}

	// ---- execute WASM in WASI sandbox ----
	runStart := time.Now()
	runCtx, runCancel := context.WithTimeout(ctx, maxTimeout)
	defer runCancel()

	wr := executeWASM(runCtx, wasmBytes, wasmArgs, wasmStdin, fsCfg, memoryPages, runCancel)
	result.Timings.RunMs = elapsedMs(runStart)
	result.Stdout = wr.stdout
	result.Stderr = wr.stderr

	switch {
	case wr.exceeded:
		result.OK = false
		result.ExitCode = -1
		result.Error = &RunError{
			Stage:   "output_limit",
			Message: "Output exceeded the 10 KiB limit.",
		}

	case runCtx.Err() == context.DeadlineExceeded || (wr.err != nil && strings.Contains(wr.err.Error(), "context deadline exceeded")):
		result.OK = false
		result.ExitCode = -1
		result.Error = &RunError{
			Stage:   "timeout",
			Message: "The program was stopped after 5 seconds.",
		}

	case wr.err != nil:
		result.OK = false
		result.ExitCode = wr.exitCode
		errMsg := wr.stderr
		if errMsg == "" {
			errMsg = wr.err.Error()
		}
		stage := "run"
		if isMemoryError(wr.err) {
			stage = "memory"
			errMsg = "Memory limit exceeded."
		}
		result.Error = &RunError{
			Stage:   stage,
			Message: errMsg,
		}

	default:
		result.OK = true
		result.ExitCode = wr.exitCode
	}

	if !result.OK {
		errMsg := "execution failed"
		errStage := "run"
		if result.Error != nil {
			if result.Error.Message != "" {
				errMsg = result.Error.Message
			}
			if result.Error.Stage != "" {
				errStage = result.Error.Stage
			}
		}
		span.SetStatus(codes.Error, errMsg)
		logError(ctx, "Code execution failed",
			slog.String("language", req.Language),
			slog.String("code_hash", codeHash),
			slog.String("stage", errStage),
			slog.String("error", errMsg),
		)
	}

	// ---- IPFS upload on success ----
	if result.OK {
		ipfsStart := time.Now()
		cid, err := uploadToIPFS(ctx, comp.fileName, req.Code, result.Stdout)
		result.Timings.IpfsMs = elapsedMs(ipfsStart)
		if err != nil {
			errMsg := "IPFS upload failed: " + err.Error()
			result.OK = false
			result.Error = &RunError{
				Stage:   "ipfs",
				Message: errMsg,
			}
			span.RecordError(err)
			span.SetStatus(codes.Error, errMsg)
			logError(ctx, "IPFS upload failed",
				slog.String("language", req.Language),
				slog.String("code_hash", codeHash),
				slog.String("error", err.Error()),
			)
		} else {
			result.CID = cid
			span.SetAttributes(attribute.String("ipfs.cid", cid))
			// Deep IPFS integration: verify content propagation in a linked span
			result.Timings.PropagationMs = verifyIPFSPropagation(ctx, cid)
		}
	}

	c.JSON(http.StatusOK, result)
}

// ===================== Helpers =====================

func elapsedMs(start time.Time) float64 {
	return float64(time.Since(start).Microseconds()) / 1000.0
}

func getExitCode(err error) int {
	if exitErr, ok := err.(*exec.ExitError); ok {
		return exitErr.ExitCode()
	}
	return 1
}

func limitStr(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max]
}

func isMemoryError(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	for _, kw := range []string{"memory", "unreachable", "out of bounds"} {
		if bytes.Contains([]byte(msg), []byte(kw)) {
			return true
		}
	}
	return false
}

func parseErrorLine(msg, fileName string) *int {
	patterns := []string{
		regexp.QuoteMeta("./"+fileName) + `:(\d+)`,              // Go: ./main.go:5:2:
		regexp.QuoteMeta(fileName) + `:(\d+)`,                   // C/C++: main.c:5:2:
		`--> ` + regexp.QuoteMeta(fileName) + `:(\d+)`,          // Rust: --> main.rs:5:5
		`File "` + regexp.QuoteMeta(fileName) + `", line (\d+)`, // Python: File "main.py", line 3
		`main.py:(\d+)`, // Python fallback
	}
	for _, p := range patterns {
		if m := regexp.MustCompile(p).FindStringSubmatch(msg); len(m) > 1 {
			if n, err := strconv.Atoi(m[1]); err == nil {
				return &n
			}
		}
	}
	return nil
}

// ===================== Main =====================

func main() {
	ctx := context.Background()
	initLogger()
	stopProfiler := initProfiler()
	defer stopProfiler()
	shutdown, err := initTracer(ctx)
	if err != nil {
		slogLogger.Warn("OpenTelemetry init failed (tracing disabled)", slog.String("error", err.Error()))
	} else {
		defer shutdown()
	}
	if tracer == nil {
		tracer = otel.Tracer("lgtm-backend")
	}
	if err := initMetrics(); err != nil {
		slogLogger.Warn("Metrics init failed", slog.String("error", err.Error()))
	}

	router := gin.New()
	router.Use(gin.Recovery(), otelgin.Middleware("lgtm-backend"), jsonLoggerMiddleware())

	router.GET("/metrics", gin.WrapH(promhttp.HandlerFor(
		promclient.DefaultGatherer,
		promhttp.HandlerOpts{EnableOpenMetrics: true},
	)))
	router.GET("/api/languages", getLanguages)
	router.POST("/api/run", runUserCode)
	router.POST("/api/share", shareSnippet)
	router.GET("/api/share/:cid", getSnippet)
	router.Run(":8080")
}
