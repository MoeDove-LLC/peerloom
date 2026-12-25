import { fileURLToPath } from 'node:url'
import tailwindcss from '@tailwindcss/vite'
import react from '@vitejs/plugin-react'
import { defineConfig } from 'vite'
import { locales } from './locales.ts'
import { notices } from './notices.ts'

export default defineConfig({
  plugins: [react(), tailwindcss(), locales(), notices()],
  resolve: { alias: { '@': fileURLToPath(new URL('./src', import.meta.url)) } },
  // The first file holds React and the other libraries; pages are loaded one by one.
  build: { outDir: 'dist', emptyOutDir: true, chunkSizeWarningLimit: 750 },
  server: { proxy: { '/api': 'http://127.0.0.1:8080', '/healthz': 'http://127.0.0.1:8080', '/logos': 'http://127.0.0.1:8080', '/auth': 'http://127.0.0.1:8080' } },
})
