import { MOCK } from './config';
import { mockLanguages, mockRun } from './mock';
import type { Language, RunResult } from './types';
import type { SharedSnippet } from './util';

const hex = (bytes: number) =>
  Array.from(crypto.getRandomValues(new Uint8Array(bytes)), (b) => b.toString(16).padStart(2, '0')).join('');

export async function getLanguages(): Promise<Language[]> {
  if (MOCK) return mockLanguages();
  const res = await fetch('/api/languages');
  if (!res.ok) throw new Error(`Could not load languages (HTTP ${res.status}).`);
  return res.json();
}

export async function shareSnippet(snippet: SharedSnippet): Promise<string> {
  if (MOCK) {
    const cid = `mock-${hex(8)}`;
    localStorage.setItem(`lgtm:share:${cid}`, JSON.stringify(snippet));
    return cid;
  }
  const res = await fetch('/api/share', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(snippet),
  });
  if (!res.ok) {
    let message = `Could not create share link (HTTP ${res.status}).`;
    try {
      const body = await res.json() as { error?: string };
      if (body.error) message = body.error;
    } catch {
      // Keep the status-based fallback for non-JSON responses.
    }
    throw new Error(message);
  }
  const data = await res.json() as { key: string; cid?: string };
  return data.key;
}

export async function getSharedSnippet(cid: string): Promise<SharedSnippet> {
  if (MOCK) {
    const raw = localStorage.getItem(`lgtm:share:${cid}`);
    if (!raw) throw new Error('Shared snippet not found');
    return JSON.parse(raw) as SharedSnippet;
  }
  const res = await fetch(`/api/share/${encodeURIComponent(cid)}`);
  if (!res.ok) {
    let message = `Could not load shared snippet (HTTP ${res.status}).`;
    try {
      const body = await res.json() as { error?: string };
      if (body.error) message = body.error;
    } catch {
      // Keep the status-based fallback for non-JSON responses.
    }
    throw new Error(message);
  }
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
