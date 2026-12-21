import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'
import pages from './src/routes.json'

const entries = new Map(pages.filter(p => p.entry !== 'legacy').map(p =>
  [p.path, p.entry === 'console' ? '/console.html' : '/index.html']))

export default defineConfig({
  plugins: [vue(), {
    name: 'rock-pages',
    configureServer(server) {
      server.middlewares.use((req, _res, next) => {
        const url = new URL(req.url || '/', 'http://localhost')
        const entry = entries.get(url.pathname)
        if (entry) req.url = entry + url.search
        next()
      })
    },
    generateBundle() {
      this.emitFile({ type: 'asset', fileName: 'routes.json', source: JSON.stringify(pages) })
    },
  }],
  publicDir: false,
  server: {
    host: '127.0.0.1',
    strictPort: true,
    proxy: {
      // Other pages and API requests keep the browser Origin for CSRF checks.
      '^/(?!(?:index|console)\\.html(?:[?#]|$)|src/|@|node_modules/)': 'http://127.0.0.1:8090',
    },
  },
  build: {
    manifest: 'manifest.json',
    rollupOptions: {
      input: ['index.html', 'console.html'],
      output: { chunkFileNames: 'assets/shared-[hash].js' },
    },
  },
})
