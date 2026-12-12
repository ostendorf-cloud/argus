import vueI18n from '@intlify/unplugin-vue-i18n/vite'
import vue from '@vitejs/plugin-vue'
import type { Plugin } from 'vite'
import { defineConfig } from 'vitest/config'

// The parts of the node request and response the mock needs.
interface MockRequest {
  method?: string
  url?: string
  headers: Record<string, string | string[] | undefined>
  on(event: 'data', listener: (chunk: { toString(): string }) => void): void
  on(event: 'end', listener: () => void): void
}

interface MockReply {
  statusCode: number
  setHeader(name: string, value: string): void
  end(body?: string): void
}

/** Answers /api and /auth from fixtures. Only `pnpm dev:mock` loads it. */
function mockApi(): Plugin {
  return {
    name: 'argus-mock-api',
    apply: 'serve',
    async configureServer(server) {
      const { handle, setMockDefaultLocale, setMockEmpty, setMockWay } = await import('./mock/handler.ts')
      // ARGUS_MOCK_DEFAULT_LOCALE=de-DE pnpm dev:mock answers that as the default locale.
      const env = (globalThis as { process?: { env: Record<string, string | undefined> } }).process?.env
      const wanted = env?.ARGUS_MOCK_DEFAULT_LOCALE
      if (wanted) setMockDefaultLocale(wanted)
      // ARGUS_MOCK_WAY=github pnpm dev:mock plays Sign in with GitHub, ARGUS_MOCK_WAY=github-reauth
      // plays a login that GitHub no longer accepts.
      if (env?.ARGUS_MOCK_WAY === 'github') setMockWay('github')
      if (env?.ARGUS_MOCK_WAY === 'github-reauth') setMockWay('github', 'reauth')
      // ARGUS_MOCK_EMPTY=1 pnpm dev:mock plays a fresh installation with nothing in it.
      if (env?.ARGUS_MOCK_EMPTY === '1') setMockEmpty()
      server.middlewares.use((request: unknown, response: unknown, next: () => void) => {
        const req = request as MockRequest
        const res = response as MockReply
        const url = req.url ?? ''
        if (!url.startsWith('/api/') && !url.startsWith('/auth/')) {
          next()
          return
        }
        let text = ''
        req.on('data', (chunk) => {
          text += chunk.toString()
        })
        req.on('end', () => {
          let body: unknown
          try {
            body = text === '' ? undefined : JSON.parse(text)
          } catch {
            body = undefined
          }
          const result = handle(req.method ?? 'GET', url, body, req.headers['x-argus-csrf'] === '1')
          res.statusCode = result.status
          if (result.body === undefined) {
            res.end()
            return
          }
          res.setHeader('Content-Type', 'application/json')
          res.end(JSON.stringify(result.body))
        })
      })
    },
  }
}

const backend = 'http://localhost:8080'

export default defineConfig(({ mode }) => ({
  plugins: [
    vue(),
    // The locale files are compiled at build time and vue-i18n ships without its message
    // compiler. Nothing is compiled in the browser, so the strict Content-Security-Policy
    // of the image (script-src 'self', no eval) holds.
    vueI18n({
      include: [new URL('./src/i18n/locales/**', import.meta.url).pathname],
      runtimeOnly: true,
      dropMessageCompiler: true,
      compositionOnly: true,
      // A text with markup in it is a mistake here: texts are never rendered as HTML.
      strictMessage: true,
    }),
    ...(mode === 'mock' ? [mockApi()] : []),
  ],
  build: {
    outDir: 'dist',
    emptyOutDir: true,
  },
  server: {
    proxy: mode === 'mock' ? undefined : { '/api': backend, '/auth': backend, '/runner': backend },
  },
  test: {
    environment: 'jsdom',
    include: ['src/**/*.test.ts'],
    restoreMocks: true,
  },
}))
