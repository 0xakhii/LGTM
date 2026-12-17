import { useState } from 'react';
import { GRAFANA_URL, IPFS_GATEWAY, LIMITS } from './config';
import type { RunResult, Stage, Status, Timings } from './types';
import { copyText, fmtMs } from './util';

const STAGE_TITLE: Record<Stage, string> = {
  compile: 'Compilation failed',
  run: 'The program crashed',
  timeout: 'Time limit reached',
  memory: 'Memory limit reached',
  output_limit: 'Output limit reached',
  ipfs: 'IPFS upload failed',
};

const STAGE_HINT: Partial<Record<Stage, string>> = {
  timeout: `Programs can run for at most ${LIMITS.timeSec} seconds. Look for an endless loop or a blocking call.`,
  memory: `Programs can use at most ${LIMITS.memoryMb} MB of memory.`,
  output_limit: `Output is cut at ${LIMITS.outputKb} kB. Print less, or summarise.`,
  ipfs: 'Your code executed, but uploading the result to IPFS failed. Check the IPFS service and trace.',
};

function traceUrl(traceId: string) {
  // The Tempo datasource uid "tempo" is set when we provision Grafana.
  const pane = {
    a: {
      datasource: 'tempo',
      queries: [{ refId: 'A', queryType: 'traceql', query: traceId, datasource: { type: 'tempo', uid: 'tempo' } }],
      range: { from: 'now-1h', to: 'now' },
    },
  };
  return `${GRAFANA_URL}/explore?schemaVersion=1&orgId=1&panes=${encodeURIComponent(JSON.stringify(pane))}`;
}

function Timeline({ t }: { t: Timings }) {
  const parts: { key: string; label: string; ms: number }[] = [];
  if (t.compileMs !== null) parts.push({ key: 'compile', label: 'Compile', ms: t.compileMs });
  parts.push({ key: 'run', label: 'Execute', ms: t.runMs });
  if (t.ipfsMs > 0) parts.push({ key: 'ipfs', label: 'IPFS upload', ms: t.ipfsMs });
  if (t.propagationMs && t.propagationMs > 0) parts.push({ key: 'propagate', label: 'Network propagation', ms: t.propagationMs });
  const visible = parts.filter((p) => p.ms > 0 || p.key === 'run');
  const total = visible.reduce((s, p) => s + p.ms, 0);

  return (
    <div>
      <div className="bar" role="img" aria-label={`Total ${fmtMs(total)}`}>
        {visible.map((p) => (
          <span key={p.key} className={`seg ${p.key}`} style={{ flexGrow: Math.max(p.ms, 1) }} />
        ))}
      </div>
      <ul className="legend">
        {visible.map((p) => (
          <li key={p.key}>
            <i className={`dot ${p.key}`} />
            <span>{p.label}</span>
            <b>{fmtMs(p.ms)}</b>
          </li>
        ))}
        <li className="total">
          <span>Total</span>
          <b>{fmtMs(total)}</b>
        </li>
      </ul>
    </div>
  );
}

function ShareCard({ cid }: { cid: string }) {
  const gateway = IPFS_GATEWAY.replace(/\/+$/, '');
  const url = `${gateway}/ipfs/${cid}`;
  const publicUrl = `https://inbrowser.link/ipfs/${cid}`;
  const [copied, setCopied] = useState(false);
  const copy = async () => {
    if (await copyText(url)) {
      setCopied(true);
      setTimeout(() => setCopied(false), 1800);
    }
  };
  return (
    <section className="share" aria-label="Share">
      <div>
        <h3>Share this run</h3>
        <p className="muted">A directory with your source code and its output, stored on IPFS.</p>
        <a className="mono url" href={url} target="_blank" rel="noreferrer">{url}</a>
        <div style={{ marginTop: '6px', fontSize: '12px' }}>
          <span className="muted">Public gateway: </span>
          <a className="mono" href={publicUrl} target="_blank" rel="noreferrer" style={{ color: 'var(--muted)', textDecoration: 'underline' }}>
            inbrowser.link/ipfs/{cid}
          </a>
        </div>
      </div>
      <div className="actions">
        <button className="ghost" onClick={copy}>{copied ? 'Copied' : 'Copy link'}</button>
        <a className="ghost" href={url} target="_blank" rel="noreferrer">Open local</a>
        <a className="ghost" href={publicUrl} target="_blank" rel="noreferrer">Open public</a>
      </div>
    </section>
  );
}

interface Props {
  status: Status;
  result: RunResult | null;
  networkError: string | null;
  elapsedMs: number;
  onGoToLine: (line: number) => void;
  onCancel: () => void;
}

export default function ResultPanel({ status, result, networkError, elapsedMs, onGoToLine, onCancel }: Props) {
  const [tab, setTab] = useState<'output' | 'trace'>('output');

  return (
    <div className="result">
      <div className="tabs" role="tablist">
        {(['output', 'trace'] as const).map((t) => (
          <button key={t} role="tab" aria-selected={tab === t} className={tab === t ? 'tab on' : 'tab'} onClick={() => setTab(t)}>
            {t === 'output' ? 'Output' : 'Trace'}
          </button>
        ))}
        {result && status === 'done' && (
          <span className={`pill ${result.ok ? 'ok' : 'bad'}`}>
            {result.ok ? 'Succeeded' : 'Failed'} · exit {result.exitCode}
          </span>
        )}
      </div>

      <div className="body" role="tabpanel">
        {tab === 'output' && (
          <>
            {status === 'idle' && (
              <div className="empty">
                <p>Your output appears here.</p>
                <p className="muted">Press Run, or Ctrl+Enter inside the editor.</p>
              </div>
            )}

            {status === 'running' && (
              <div className="empty" aria-live="polite">
                <div className="spinner" />
                <p>Running your code… {(elapsedMs / 1000).toFixed(1)} s</p>
                <button className="link" onClick={onCancel}>Cancel</button>
              </div>
            )}

            {status === 'failed' && (
              <div className="error" role="alert">
                <h3>Couldn’t reach the playground server</h3>
                <p>{networkError}</p>
                <p className="muted">Check that the backend is running, then press Run again.</p>
              </div>
            )}

            {status === 'done' && result && (
              <>
                {result.error && (
                  <div className="error" role="alert">
                    <h3>{STAGE_TITLE[result.error.stage]}</h3>
                    <pre className="mono">{result.error.message}</pre>
                    {STAGE_HINT[result.error.stage] && <p className="muted">{STAGE_HINT[result.error.stage]}</p>}
                    {result.error.line && (
                      <button className="ghost" onClick={() => onGoToLine(result.error!.line!)}>
                        Go to line {result.error.line}
                      </button>
                    )}
                  </div>
                )}

                {!(result.error?.stage === 'compile') && (
                  <pre className="terminal mono">
                    {result.stdout && <span className="out">{result.stdout}</span>}
                    {result.stderr && <span className="err">{result.stderr}</span>}
                    {!result.stdout && !result.stderr && <span className="dim">The program finished without printing anything.</span>}
                  </pre>
                )}

                {result.cid && <ShareCard cid={result.cid} />}
              </>
            )}
          </>
        )}

        {tab === 'trace' && (
          <>
            {!result || status === 'running' ? (
              <div className="empty">
                <p>No trace yet.</p>
                <p className="muted">Run your code to see where the time went.</p>
              </div>
            ) : (
              <div className="trace">
                <h3>Where the time went</h3>
                <Timeline t={result.timings} />
                <dl className="ids">
                  {result.codeHash && (<><dt>Code hash</dt><dd className="mono">{result.codeHash}</dd></>)}
                  {result.cid && (<><dt>IPFS CID</dt><dd className="mono">{result.cid}</dd></>)}
                  {result.traceId && (<><dt>Trace ID</dt><dd className="mono">{result.traceId}</dd></>)}
                </dl>
                {result.traceId && (
                  <a className="ghost" href={traceUrl(result.traceId)} target="_blank" rel="noreferrer">
                    Open trace in Grafana
                  </a>
                )}
              </div>
            )}
          </>
        )}
      </div>
    </div>
  );
}
