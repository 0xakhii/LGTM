import { MOCK } from './config';
import { mockLanguages, mockRun } from './mock';
import type { Language, RunResult } from './types';

const hex = (bytes: number) =>
  Array.from(crypto.getRandomValues(new Uint8Array(bytes)), (b) => b.toString(16).padStart(2, '0')).join('');

export async function getLanguages(): Promise<Language[]> {
  if (MOCK) return mockLanguages();
  const res = await fetch('/api/languages');
  if (!res.ok) throw new Error(`Could not load languages (HTTP ${res.status}).`);
  return res.json();
}

export async function runCode(language: string, code: string, signal: AbortSignal): Promise<RunResult> {
  if (MOCK) return mockRun(language, code, signal);

  // W3C trace context: the backend continues this trace, so the browser request is the root.
  const traceId = hex(16);
  const res = await fetch('/api/run', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', traceparent: `00-${traceId}-${hex(8)}-01` },
    body: JSON.stringify({ language, code }),
    signal,
  });
  if (!res.ok) throw new Error(`The server answered with HTTP ${res.status}.`);
  const data = (await res.json()) as RunResult;
  return { ...data, traceId: data.traceId ?? traceId };
}
