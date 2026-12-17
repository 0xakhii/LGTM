import { useCallback, useEffect, useRef, useState } from 'react';
import Editor, { type OnMount } from '@monaco-editor/react';
import { getLanguages, getSharedSnippet, runCode, shareSnippet } from './api';
import ResultPanel from './ResultPanel';
import type { Language, RunResult, Status } from './types';
import { copyText, createShareUrl, loadJSON, readSharedCid, saveJSON, type SharedSnippet } from './util';

type MonacoApi = Parameters<OnMount>[1];
type EditorApi = Parameters<OnMount>[0];

type Toast = {
  id: number;
  title: string;
  message: string;
  kind: 'error' | 'success';
};

function Toast({ toast, onClose }: { toast: Toast | null; onClose: () => void }) {
  if (!toast) return null;
  return (
    <div className={`toast ${toast.kind}`} role={toast.kind === 'error' ? 'alert' : 'status'}>
      <div>
        <strong>{toast.title}</strong>
        <p>{toast.message}</p>
      </div>
      <button type="button" aria-label="Close notification" onClick={onClose}>×</button>
    </div>
  );
}

function ShareView({ snippet, onOpenInPlayground }: { snippet: SharedSnippet; onOpenInPlayground: () => void }) {
  const [copied, setCopied] = useState(false);
  const lines = snippet.code.split('\n');

  const copy = async () => {
    const ok = await copyText(snippet.code);
    if (ok) {
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1600);
    }
  };

  return (
    <div className="share-page">
      <header className="share-header">
        <div className="brand">
          <span className="mark" aria-hidden="true" />
          <h1>LGTM <span>shared snippet</span></h1>
        </div>
        <div className="actions">
          <button className="ghost" onClick={copy}>{copied ? 'Copied' : 'Copy code'}</button>
          <button type="button" className="run share-open" onClick={onOpenInPlayground}>Open in playground</button>
        </div>
      </header>

      <main className="share-surface">
        <article className="shared-code">
          <div className="shared-file mono">
            <span>{snippet.fileName}</span>
            <span className="language-tag">{snippet.language}</span>
          </div>
          <div className="code-window" role="region" aria-label="Shared code">
            <ol className="line-numbers" aria-hidden="true">
              {lines.map((_, index) => <li key={index}>{index + 1}</li>)}
            </ol>
            <pre><code>{snippet.code}</code></pre>
          </div>
        </article>
      </main>
    </div>
  );
}

export default function App() {
  const [shareCid, setShareCid] = useState(() => readSharedCid());
  const [sharedSnippet, setSharedSnippet] = useState<SharedSnippet | null>(null);
  const [shareLoadError, setShareLoadError] = useState<string | null>(null);
  const [toast, setToast] = useState<Toast | null>(null);

  const showToast = (title: string, message: string, kind: Toast['kind'] = 'error') => {
    setToast({ id: Date.now(), title, message, kind });
  };

  useEffect(() => {
    if (!toast) return;
    const timeout = window.setTimeout(() => setToast(null), toast.kind === 'error' ? 6000 : 2600);
    return () => window.clearTimeout(timeout);
  }, [toast]);
  const [languages, setLanguages] = useState<Language[]>([]);
  const [langId, setLangId] = useState<string>(() => loadJSON('lgtm:lang', ''));
  const [drafts, setDrafts] = useState<Record<string, string>>(() => loadJSON('lgtm:drafts', {}));
  const [loadError, setLoadError] = useState<string | null>(null);

  const [status, setStatus] = useState<Status>('idle');
  const [result, setResult] = useState<RunResult | null>(null);
  const [networkError, setNetworkError] = useState<string | null>(null);
  const [elapsedMs, setElapsedMs] = useState(0);

  const editorRef = useRef<EditorApi | null>(null);
  const monacoRef = useRef<MonacoApi | null>(null);
  const abortRef = useRef<AbortController | null>(null);

  useEffect(() => {
    getLanguages().then(setLanguages).catch((e: Error) => {
      setLoadError(e.message);
      showToast('Couldn’t load languages', e.message);
    });
  }, []);

  useEffect(() => {
    if (!shareCid) return;
    getSharedSnippet(shareCid).then(setSharedSnippet).catch((e: Error) => {
      setShareLoadError(e.message);
      showToast('Couldn’t load shared snippet', e.message);
    });
  }, [shareCid]);

  useEffect(() => {
    if (!sharedSnippet || !languages.length) return;
    setLangId(sharedSnippet.language);
    setDrafts((drafts) => ({ ...drafts, [sharedSnippet.language]: sharedSnippet.code }));
  }, [languages, sharedSnippet]);

  const lang = languages.find((l) => l.id === langId) ?? languages[0];
  const code = lang ? drafts[lang.id] ?? lang.example : '';

  useEffect(() => saveJSON('lgtm:drafts', drafts), [drafts]);
  useEffect(() => { if (lang) saveJSON('lgtm:lang', lang.id); }, [lang]);

  useEffect(() => {
    if (status !== 'running') return;
    const start = performance.now();
    const t = setInterval(() => setElapsedMs(performance.now() - start), 100);
    return () => clearInterval(t);
  }, [status]);

  const clearMarkers = () => {
    const model = editorRef.current?.getModel();
    if (model && monacoRef.current) monacoRef.current.editor.setModelMarkers(model, 'lgtm', []);
  };

  const markLine = (line: number, message: string) => {
    const model = editorRef.current?.getModel();
    const monaco = monacoRef.current;
    if (!model || !monaco || line > model.getLineCount()) return;
    monaco.editor.setModelMarkers(model, 'lgtm', [{
      startLineNumber: line, endLineNumber: line, startColumn: 1, endColumn: model.getLineMaxColumn(line),
      message, severity: monaco.MarkerSeverity.Error,
    }]);
  };

  const goToLine = (line: number) => {
    editorRef.current?.revealLineInCenter(line);
    editorRef.current?.setPosition({ lineNumber: line, column: 1 });
    editorRef.current?.focus();
  };

  const run = useCallback(async () => {
    if (!lang || status === 'running') return;
    clearMarkers();
    setStatus('running');
    setResult(null);
    setNetworkError(null);
    setElapsedMs(0);
    const ctrl = new AbortController();
    abortRef.current = ctrl;
    try {
      const r = await runCode(lang.id, code, ctrl.signal);
      setResult(r);
      setStatus('done');
      if (r.error?.stage === 'compile' && r.error.line) markLine(r.error.line, r.error.message);
    } catch (e) {
      if ((e as Error).name === 'AbortError') { setStatus('idle'); return; }
      const message = (e as Error).message;
      setNetworkError(message);
      setStatus('failed');
      showToast('Run failed', message);
    }
  }, [lang, code, status]);

  // The editor shortcut is registered once, so it calls through a ref to avoid a stale closure.
  const runRef = useRef(run);
  runRef.current = run;

  const onMount: OnMount = (editor, monaco) => {
    editorRef.current = editor;
    monacoRef.current = monaco;
    editor.addCommand(monaco.KeyMod.CtrlCmd | monaco.KeyCode.Enter, () => runRef.current());
  };

  const reset = () => {
    if (!lang) return;
    setDrafts((d) => { const { [lang.id]: _drop, ...rest } = d; return rest; });
    clearMarkers();
  };

  const [shareLabel, setShareLabel] = useState('Share');
  const share = async () => {
    if (!lang) return;
    setShareLabel('Sharing...');
    let url: string;
    try {
      const cid = await shareSnippet({ language: lang.id, fileName: lang.fileName, code });
      url = createShareUrl(cid);
    } catch (e) {
      const message = (e as Error).message;
      setShareLabel('Share failed');
      showToast('Couldn’t create share link', message);
      window.setTimeout(() => setShareLabel('Share'), 1600);
      return;
    }
    if (navigator.share) {
      try {
        await navigator.share({ title: `${lang.label} snippet`, text: 'Shared from LGTM', url });
        setShareLabel('Shared');
        window.setTimeout(() => setShareLabel('Share'), 1600);
        return;
      } catch (e) {
        if ((e as Error).name === 'AbortError') {
          setShareLabel('Share');
          return;
        }
        showToast('Sharing unavailable', (e as Error).message);
      }
    }
    if (await copyText(url)) {
      setShareLabel('Link copied');
      showToast('Share link copied', 'The link is ready to send.', 'success');
      window.setTimeout(() => setShareLabel('Share'), 1600);
    } else {
      showToast('Couldn’t copy link', 'Allow clipboard access or copy the share URL manually.');
    }
  };

  const openSharedInPlayground = () => {
    if (sharedSnippet) {
      setLangId(sharedSnippet.language);
      setDrafts((d) => ({ ...d, [sharedSnippet.language]: sharedSnippet.code }));
    }
    window.history.replaceState(null, '', window.location.pathname + window.location.search);
    setShareCid(null);
  };

  if (shareCid) {
    if (shareLoadError) return <><Toast toast={toast} onClose={() => setToast(null)} /><div className="share-page"><main className="share-surface"><div className="error flat"><h3>Couldn’t load shared snippet</h3><p>{shareLoadError}</p></div></main></div></>;
    if (!sharedSnippet) return <div className="share-page"><main className="share-surface"><div className="spinner" aria-label="Loading shared snippet" /></main></div>;
    return <ShareView snippet={sharedSnippet} onOpenInPlayground={openSharedInPlayground} />;
  }

  const running = status === 'running';

  return (
    <div className="app">
      <header className="top">
        <div className="brand">
          <span className="mark" aria-hidden="true" />
          <h1>LGTM <span>playground</span></h1>
        </div>

        <div className="controls">
          <label className="select">
            <span className="sr">Language</span>
            <select value={lang?.id ?? ''} onChange={(e) => { setLangId(e.target.value); clearMarkers(); }} disabled={!languages.length}>
              {languages.map((l) => <option key={l.id} value={l.id}>{l.label}</option>)}
            </select>
          </label>
          <button className="ghost" onClick={reset} disabled={!lang}>Reset example</button>
          <button className="ghost" onClick={share} disabled={!lang}>{shareLabel}</button>
          <button className="run" onClick={run} disabled={running || !lang}>
            {running ? <><span className="spinner sm" /> Running</> : <>Run <kbd>Ctrl ⏎</kbd></>}
          </button>
        </div>
      </header>

      <main className="panes">
        <section className="editor" aria-label="Code editor">
          {loadError && <div className="error flat" role="alert"><h3>Couldn’t load languages</h3><p>{loadError}</p></div>}
          {lang && (
            <>
              <div className="filetab mono">{lang.fileName}</div>
              <Editor
                path={lang.fileName}
                language={lang.monacoId}
                value={code}
                theme="lgtm"
                beforeMount={(monaco) => monaco.editor.defineTheme('lgtm', {
                  base: 'vs', inherit: true, rules: [],
                  colors: { 'editor.background': '#FFFFFF', 'editor.lineHighlightBackground': '#F4F7FA', 'editorLineNumber.foreground': '#9AA7B4' },
                })}
                onMount={onMount}
                onChange={(v) => { setDrafts((d) => ({ ...d, [lang.id]: v ?? '' })); clearMarkers(); }}
                options={{
                  minimap: { enabled: false }, fontSize: 14, fontFamily: "'JetBrains Mono Variable', monospace",
                  scrollBeyondLastLine: false, automaticLayout: true, padding: { top: 12 },
                  insertSpaces: lang.monacoId !== 'go', tabSize: 4,
                }}
              />
            </>
          )}
        </section>

        <ResultPanel
          status={status}
          result={result}
          networkError={networkError}
          elapsedMs={elapsedMs}
          onGoToLine={goToLine}
          onCancel={() => abortRef.current?.abort()}
        />
      </main>

      <footer className="footer">
        LGTM by <a href="https://profile.intra.42.fr/users/ojamal" target="_blank">ojamal</a>
      </footer>
      <Toast toast={toast} onClose={() => setToast(null)} />
    </div>
  );
}
