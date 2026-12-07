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
      const { handle } = await import('./mock/handler.ts')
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
  plugins: [vue(), ...(mode === 'mock' ? [mockApi()] : [])],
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
