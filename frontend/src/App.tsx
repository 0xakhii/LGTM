import { useCallback, useEffect, useRef, useState } from 'react';
import Editor, { type OnMount } from '@monaco-editor/react';
import { getLanguages, runCode } from './api';
import ResultPanel from './ResultPanel';
import type { Language, RunResult, Status } from './types';
import { loadJSON, saveJSON } from './util';

type MonacoApi = Parameters<OnMount>[1];
type EditorApi = Parameters<OnMount>[0];

export default function App() {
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
    getLanguages().then(setLanguages).catch((e: Error) => setLoadError(e.message));
  }, []);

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
      setNetworkError((e as Error).message);
      setStatus('failed');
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
    </div>
  );
}
