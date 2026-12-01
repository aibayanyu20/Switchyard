import { fileURLToPath, URL } from 'node:url'
import { AntdvNextResolver } from '@antdv-next/auto-import-resolver'
import vue from '@vitejs/plugin-vue'
import UnoCSS from 'unocss/vite'
import Components from 'unplugin-vue-components/vite'
import { defineConfig } from 'vite'

export default defineConfig({
  plugins: [
    vue(),
    UnoCSS(),
    Components({
      // only resolve library components; app components are imported explicitly
      dirs: [],
      resolvers: [AntdvNextResolver()],
      dts: 'src/components.d.ts',
    }),
  ],
  resolve: {
    alias: [
      { find: '@', replacement: fileURLToPath(new URL('./src', import.meta.url)) },
      // monaco's json worker manager imports internal/common/workers.js, which side-effect
      // imports every editor contribution; swap in a slim copy (see src/monaco/workers.ts)
      { find: /^(?:\.\.\/)+internal\/common\/workers\.js$/, replacement: fileURLToPath(new URL('./src/monaco/workers.ts', import.meta.url)) },
    ],
  },
  server: {
    proxy: {
      // ws: /api/live (v0.16 实时推送)
      '/api': { target: 'http://127.0.0.1:8880', changeOrigin: false, ws: true },
    },
  },
  // Monaco's workers use dynamic import(), so they must be module workers (iife would fail).
  worker: { format: 'es' },
  // dev only: prebundle every monaco entry used by src/monaco/setup.ts in one go, so opening
  // the first editor doesn't trigger a re-optimize + full reload
  optimizeDeps: {
    include: [
      'monaco-editor/nls/lang/zh-cn',
      'monaco-editor/editor/editor.api',
      ...['codicon', 'clipboard', 'contextmenu', 'find', 'folding', 'format', 'hover', 'bracketMatching', 'comment', 'linesOperations', 'wordHighlighter', 'suggest', 'placeholderText', 'readOnlyMessage', 'gotoError', 'snippet', 'wordOperations', 'cursorUndo']
        .map(f => `monaco-editor/features/${f}/register`),
      'monaco-editor/editor/contrib/suggest/browser/suggestController',
      'monaco-editor/languages/features/json/register',
      ...['shell', 'powershell', 'bat', 'yaml'].map(l => `monaco-editor/languages/definitions/${l}/register`),
      // v0.16 rules code mode (lazy-loaded with the code pane)
      'yaml',
    ],
  },
  build: {
    outDir: 'dist',
    emptyOutDir: true,
    // the lazily loaded monaco chunk is ~3.6 MB minified; everything else stays far below this
    chunkSizeWarningLimit: 4000,
    rolldownOptions: {
      output: {
        codeSplitting: {
          groups: [
            {
              // monaco (+ its deps) and src/monaco/* in one named async chunk, never in app chunks
              name: 'monaco',
              test: /[\\/]node_modules[\\/](?:\.pnpm[\\/][^\\/]+[\\/]node_modules[\\/])?(?:monaco-editor|marked|dompurify|@vscode[\\/]diff)[\\/]|[\\/]src[\\/]monaco[\\/]/,
              priority: 20,
              // don't drag shared app deps (vue, pinia, stores) into it: the entry must not import this chunk
              includeDependenciesRecursively: false,
            },
          ],
        },
      },
    },
  },
})
