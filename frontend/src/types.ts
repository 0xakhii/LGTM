export interface Language {
  id: string;        // "go", "rust", "c"
  label: string;     // "Go"
  monacoId: string;  // Monaco language id
  fileName: string;  // "main.go"
  example: string;   // pre-loaded program
}

export type Stage = 'compile' | 'run' | 'timeout' | 'memory' | 'output_limit' | 'ipfs';

export interface RunError {
  stage: Stage;
  message: string;
  line?: number;
}

export interface Timings {
  compileMs: number | null; // null for languages that are not compiled
  runMs: number;
  ipfsMs: number;
  propagationMs?: number | null;
}

export interface RunResult {
  ok: boolean;
  stdout: string;
  stderr: string;
  exitCode: number;
  error?: RunError;
  timings: Timings;
  cid?: string;
  traceId?: string;
  codeHash?: string;
}

export type Status = 'idle' | 'running' | 'done' | 'failed';
