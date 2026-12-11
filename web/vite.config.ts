import { defineConfig } from 'vite';
import react from '@vitejs/plugin-react';

const apiTarget =
  (globalThis as { process?: { env?: Record<string, string | undefined> } }).process?.env
    ?.RVT_API_TARGET || 'http://127.0.0.1:8787';

// 前端最终由 Go 端通过 go:embed 打包，资源以相对路径引用，
// 因此 base 必须是 './'，产物直接落到 web/dist/。
export default defineConfig(({ mode }) => ({
  base: './',
  plugins: [react()],
  esbuild:
    mode === 'production'
      ? {
          drop: ['console', 'debugger'],
          legalComments: 'none',
        }
      : undefined,
  build: {
    outDir: 'dist',
    assetsDir: 'assets',
    emptyOutDir: true,
    sourcemap: false,
    minify: 'esbuild',
    chunkSizeWarningLimit: 900,
  },
  server: {
    host: '127.0.0.1',
    port: 5173,
    strictPort: false,
    proxy: {
      // 开发期把 API / SSE 转发到本地后端。
      '/api': {
        target: apiTarget,
        changeOrigin: false,
      },
    },
  },
  preview: {
    port: 4173,
    proxy: {
      '/api': {
        target: 'http://127.0.0.1:8787',
        changeOrigin: false,
      },
    },
  },
}));
