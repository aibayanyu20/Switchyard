// Drop-in replacement for monaco-editor's internal/common/workers.js (aliased in vite.config.ts).
// The original re-imports every editor contribution (diff editor, inline completions, quick
// access, sticky scroll …) as side effects, which would undo the trimmed feature list in
// setup.ts and add ~1 MB. This keeps only createWebWorker, same logic, workers come from
// MonacoEnvironment.getWorker (see setup.ts).
import type * as Monaco from 'monaco-editor/editor/editor.api'
import { editor } from 'monaco-editor/editor/editor.api'

interface WorkerOpts {
  moduleId: string
  label?: string
  createWorker?: () => Worker
  createData?: unknown
  host?: Record<string, Function>
  keepIdleModels?: boolean
}

function getWorker(label: string, createWorker?: () => Worker): Worker | Promise<Worker> {
  const env = globalThis.MonacoEnvironment
  if (env?.getWorker)
    return env.getWorker('workerMain.js', label)
  if (env?.getWorkerUrl)
    return new Worker(env.getWorkerUrl('workerMain.js', label), { name: label, type: 'module' })
  if (createWorker)
    return createWorker()
  throw new Error('You must define a function MonacoEnvironment.getWorkerUrl or MonacoEnvironment.getWorker')
}

export function createWebWorker<T extends object>(opts: WorkerOpts): Monaco.editor.MonacoWebWorker<T> {
  const worker = Promise.resolve(getWorker(opts.label ?? 'monaco-editor-worker', opts.createWorker)).then((w) => {
    w.postMessage('ignore')
    w.postMessage(opts.createData)
    return w
  })
  return editor.createWebWorker<T>({ worker, host: opts.host, keepIdleModels: opts.keepIdleModels })
}
