import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'

// During development, proxy /api (including websockets) to a running vane-daemon.
export default defineConfig({
  plugins: [react()],
  // Dev-only: when the daemon is started with VANE_API_TOKEN=xxx, the same
  // value is compiled into the dev bundle so HMR development can authenticate.
  define: {
    __VANE_DEV_TOKEN__: JSON.stringify(process.env.VANE_API_TOKEN || ''),
  },
  server: {
    port: 5173,
    proxy: {
      '/api': {
        target: process.env.VANE_API_TARGET || 'http://127.0.0.1:17890',
        changeOrigin: true,
        ws: true,
        headers: process.env.VANE_API_TOKEN ? { 'X-Vane-Token': process.env.VANE_API_TOKEN } : undefined,
      },
    },
  },
  build: {
    outDir: 'dist',
    emptyOutDir: true,
    target: 'es2020',
  },
})
