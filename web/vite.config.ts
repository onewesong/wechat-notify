import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'

// The build output lands in web/dist, which is committed to git and embedded
// into the Go binary via //go:embed (see ../embed.go).
export default defineConfig({
  plugins: [react()],
  build: {
    outDir: 'dist',
    emptyOutDir: true,
    assetsDir: 'assets',
  },
  server: {
    proxy: {
      '/api': 'http://127.0.0.1:9478',
      '/login': 'http://127.0.0.1:9478',
    },
  },
})
