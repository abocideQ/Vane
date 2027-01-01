import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'

// During development, proxy /api (including websockets) to a running vane-daemon.
export default defineConfig({
  plugins: [react()],
  server: {
    port: 5173,
    proxy: {
      '/api': {
        target: process.env.VANE_API_TARGET || 'http://127.0.0.1:17890',
        changeOrigin: true,
        ws: true,
      },
    },
  },
  build: {
    outDir: 'dist',
    emptyOutDir: true,
    target: 'es2020',
  },
})
