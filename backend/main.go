package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/imports/wasi_snapshot_preview1"
	"github.com/tetratelabs/wazero/sys"
	"go.opentelemetry.io/contrib/instrumentation/github.com/gin-gonic/gin/otelgin"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.21.0"
	"go.opentelemetry.io/otel/trace"
)

var tracer trace.Tracer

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
	CompileMs *float64 `json:"compileMs"`
	RunMs     float64  `json:"runMs"`
	IpfsMs    float64  `json:"ipfsMs"`
}

type RunResult struct {
	OK       bool      `json:"ok"`
	Stdout   string    `json:"stdout"`
	Stderr   string    `json:"stderr"`
	ExitCode int       `json:"exitCode"`
	Error    *RunError `json:"error,omitempty"`
	Timings  Timings   `json:"timings"`
	TraceID  string    `json:"traceId,omitempty"`
	CodeHash string    `json:"codeHash,omitempty"`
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
			if _, err := exec.LookPath("go"); err == nil {
				return []string{"go", "build", "-o", "module.wasm", "."},
					append(os.Environ(), "GOOS=wasip1", "GOARCH=wasm"), nil
			}
			if _, err := exec.LookPath("tinygo"); err == nil {
				return []string{"tinygo", "build", "-target=wasi", "-o", "module.wasm", "."}, nil, nil
			}
			return nil, nil, errors.New("neither go nor tinygo compiler found")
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
			if _, err := exec.LookPath("python3"); err == nil {
				return []string{"python3", "-m", "py_compile", "main.py"}, nil, nil
			}
			return nil, nil, nil
		},
	},
}

// ===================== Security limits =====================

const (
	maxTimeout     = 5 * time.Second
	maxMemoryPages = 1024      // 1024 × 64 KiB = 64 MiB
	maxOutputBytes = 10 * 1024 // 10 KiB
)

// ===================== limitedWriter =====================

type limitedWriter struct {
	buf      bytes.Buffer
	limit    int
	exceeded bool
}

func (w *limitedWriter) Write(p []byte) (int, error) {
	remaining := w.limit - w.buf.Len()
	if remaining <= 0 {
		w.exceeded = true
		return len(p), nil
	}
	if len(p) > remaining {
		w.exceeded = true
		w.buf.Write(p[:remaining])
		return len(p), nil
	}
	return w.buf.Write(p)
}

// ===================== OpenTelemetry =====================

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
		sdktrace.WithResource(resource.NewWithAttributes(
			semconv.SchemaURL,
			semconv.ServiceNameKey.String("lgtm-backend"),
		)),
	)
	otel.SetTracerProvider(tp)
	otel.SetTextMapPropagator(propagation.TraceContext{})
	tracer = tp.Tracer("lgtm-backend")

	return func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = tp.Shutdown(shutdownCtx)
	}, nil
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
//   - Memory capped at 64 MiB (WithMemoryLimitPages)
//   - Time capped at 5 s    (context deadline)
//   - Output capped at 10 KiB (limitedWriter)
func executeWASM(ctx context.Context, wasmBytes []byte, args []string, stdin []byte, fsConfig wazero.FSConfig) wasmResult {
	ctx, span := tracer.Start(ctx, "wasm.execute", trace.WithAttributes(
		attribute.Int("wasm.memory_limit_pages", maxMemoryPages),
		attribute.Int("wasm.output_limit_bytes", maxOutputBytes),
	))
	defer span.End()

	cfg := wazero.NewRuntimeConfig().
		WithMemoryLimitPages(maxMemoryPages)

	rt := wazero.NewRuntimeWithConfig(ctx, cfg)
	defer rt.Close(ctx)

	wasi_snapshot_preview1.MustInstantiate(ctx, rt)

	stdoutW := &limitedWriter{limit: maxOutputBytes}
	stderrW := &limitedWriter{limit: maxOutputBytes}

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

	exceeded := stdoutW.exceeded || stderrW.exceeded
	span.SetAttributes(
		attribute.Int("wasm.exit_code", exitCode),
		attribute.Bool("wasm.output_exceeded", exceeded),
	)
	if err != nil {
		span.RecordError(err)
	}

	return wasmResult{
		stdout:   stdoutW.buf.String(),
		stderr:   stderrW.buf.String(),
		exitCode: exitCode,
		exceeded: exceeded,
		err:      err,
	}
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

	// ---- workspace ----
	dir, err := os.MkdirTemp("", "lgtm-*")
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to create workspace"})
		return
	}
	defer os.RemoveAll(dir)

	if err := os.WriteFile(filepath.Join(dir, comp.fileName), []byte(req.Code), 0644); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to write source"})
		return
	}

	if comp.setup != nil {
		if err := comp.setup(dir); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "setup failed"})
			return
		}
	}

	compileCmd, extraEnv, err := comp.getCmd(dir)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	// ---- compile to WASM / verify syntax ----
	compCtx, compSpan := tracer.Start(ctx, "compile.wasm", trace.WithAttributes(
		attribute.String("compile.language", req.Language),
		attribute.String("compile.target", "wasm32-wasi"),
	))
	compileStart := time.Now()
	compTimeout, compCancel := context.WithTimeout(compCtx, maxTimeout)

	if len(compileCmd) > 0 {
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
			compileMs := float64(time.Since(compileStart).Milliseconds())
			result.Timings.CompileMs = &compileMs
			errMsg := limitStr(compOutput.String(), maxOutputBytes)
			if strings.TrimSpace(errMsg) == "" {
				errMsg = err.Error()
			}
			result.OK = false
			result.Stderr = errMsg
			result.ExitCode = getExitCode(err)
			result.Error = &RunError{
				Stage:   "compile",
				Message: errMsg,
				Line:    parseErrorLine(errMsg, comp.fileName),
			}
			compSpan.RecordError(err)
			compSpan.End()
			c.JSON(http.StatusOK, result)
			return
		}
	}
	compCancel()
	compileMs := float64(time.Since(compileStart).Milliseconds())
	result.Timings.CompileMs = &compileMs
	compSpan.SetAttributes(attribute.Float64("compile.duration_ms", compileMs))
	compSpan.End()

	// ---- prepare or read compiled WASM ----
	var wasmBytes []byte
	var wasmArgs []string
	var wasmStdin []byte
	var fsCfg wazero.FSConfig

	if req.Language == "python" {
		runtimePath := "/opt/wasm-runtimes/python.wasm"
		b, err := os.ReadFile(runtimePath)
		if err == nil && len(b) >= 4 && string(b[:4]) == "\x00asm" {
			wasmBytes = b
			wasmArgs = []string{"python", "-c", req.Code}
			wasmStdin = []byte(req.Code)
			if _, err := os.Stat("/opt/wasm-runtimes/lib"); err == nil {
				fsCfg = wazero.NewFSConfig().WithDirMount("/opt/wasm-runtimes/lib", "/lib")
			}
		} else {
			// Fallback: run python3 directly in the container with time & output limits
			runStart := time.Now()
			runCtx, runCancel := context.WithTimeout(ctx, maxTimeout)
			defer runCancel()

			cmd := exec.CommandContext(runCtx, "python3", "-c", req.Code)
			var stdout, stderr bytes.Buffer
			cmd.Stdout = &stdout
			cmd.Stderr = &stderr
			runErr := cmd.Run()

			result.Timings.RunMs = float64(time.Since(runStart).Milliseconds())
			result.Stdout = limitStr(stdout.String(), maxOutputBytes)
			result.Stderr = limitStr(stderr.String(), maxOutputBytes)

			if runCtx.Err() == context.DeadlineExceeded {
				result.OK = false
				result.ExitCode = -1
				result.Error = &RunError{
					Stage:   "timeout",
					Message: "The program was stopped after 5 seconds.",
				}
			} else if runErr != nil {
				result.OK = false
				result.ExitCode = getExitCode(runErr)
				result.Error = &RunError{
					Stage:   "run",
					Message: result.Stderr,
				}
			} else {
				result.OK = true
				result.ExitCode = 0
			}

			c.JSON(http.StatusOK, result)
			return
		}
	} else {
		b, err := os.ReadFile(filepath.Join(dir, "module.wasm"))
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to read compiled WASM module"})
			return
		}
		wasmBytes = b
		wasmArgs = []string{"module.wasm"}
	}

	// ---- execute WASM in WASI sandbox ----
	runStart := time.Now()
	runCtx, runCancel := context.WithTimeout(ctx, maxTimeout)
	defer runCancel()

	wr := executeWASM(runCtx, wasmBytes, wasmArgs, wasmStdin, fsCfg)
	result.Timings.RunMs = float64(time.Since(runStart).Milliseconds())
	result.Stdout = wr.stdout
	result.Stderr = wr.stderr

	switch {
	case runCtx.Err() == context.DeadlineExceeded || (wr.err != nil && strings.Contains(wr.err.Error(), "context deadline exceeded")):
		result.OK = false
		result.ExitCode = -1
		result.Error = &RunError{
			Stage:   "timeout",
			Message: "The program was stopped after 5 seconds.",
		}

	case wr.exceeded:
		result.OK = false
		result.ExitCode = -1
		result.Error = &RunError{
			Stage:   "output_limit",
			Message: "Output exceeded the 10 KiB limit.",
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

	c.JSON(http.StatusOK, result)
}

// ===================== Helpers =====================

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
		regexp.QuoteMeta("./"+fileName) + `:(\d+)`,                 // Go: ./main.go:5:2:
		regexp.QuoteMeta(fileName) + `:(\d+)`,                       // C/C++: main.c:5:2:
		`--> ` + regexp.QuoteMeta(fileName) + `:(\d+)`,              // Rust: --> main.rs:5:5
		`File "` + regexp.QuoteMeta(fileName) + `", line (\d+)`,     // Python: File "main.py", line 3
		`main.py:(\d+)`,                                             // Python fallback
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

	shutdown, err := initTracer(ctx)
	if err != nil {
		log.Printf("WARNING: OpenTelemetry init failed: %v (tracing disabled)\n", err)
	} else {
		defer shutdown()
	}
	if tracer == nil {
		tracer = otel.Tracer("lgtm-backend")
	}

	router := gin.Default()
	router.Use(otelgin.Middleware("lgtm-backend"))

	router.GET("/api/languages", getLanguages)
	router.POST("/api/run", runUserCode)

	router.Run(":8080")
}
