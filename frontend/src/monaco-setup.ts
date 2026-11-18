// Bundle Monaco locally (no CDN) so the playground works fully inside the VM.
import * as monaco from 'monaco-editor';
import { loader } from '@monaco-editor/react';
import editorWorker from 'monaco-editor/esm/vs/editor/editor.worker?worker';

self.MonacoEnvironment = { getWorker: () => new editorWorker() };
loader.config({ monaco });
