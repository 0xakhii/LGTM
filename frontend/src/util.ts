// navigator.clipboard only exists in secure contexts, and http://lgtm.local is not one,
// so fall back to a hidden textarea + execCommand.
export async function copyText(text: string): Promise<boolean> {
  try {
    if (navigator.clipboard && window.isSecureContext) {
      await navigator.clipboard.writeText(text);
      return true;
    }
  } catch {
    /* fall through */
  }
  const ta = document.createElement('textarea');
  ta.value = text;
  ta.style.position = 'fixed';
  ta.style.opacity = '0';
  document.body.appendChild(ta);
  ta.select();
  try {
    return document.execCommand('copy');
  } finally {
    document.body.removeChild(ta);
  }
}

export const fmtMs = (ms: number) => (ms >= 1000 ? `${(ms / 1000).toFixed(2)} s` : `${Math.round(ms)} ms`);

export function loadJSON<T>(key: string, fallback: T): T {
  try {
    const raw = localStorage.getItem(key);
    return raw ? (JSON.parse(raw) as T) : fallback;
  } catch {
    return fallback;
  }
}

export function saveJSON(key: string, value: unknown) {
  try {
    localStorage.setItem(key, JSON.stringify(value));
  } catch {
    /* storage can be unavailable; drafts are a convenience only */
  }
}

export interface SharedSnippet {
  language: string;
  fileName: string;
  code: string;
}

export function createShareUrl(key: string): string {
  return `${window.location.origin}${window.location.pathname}#share=${encodeURIComponent(key)}`;
}

export function readSharedCid(hash = window.location.hash): string | null {
  if (!hash.startsWith('#share=')) return null;
  const cid = hash.slice('#share='.length);
  return cid ? decodeURIComponent(cid) : null;
}
