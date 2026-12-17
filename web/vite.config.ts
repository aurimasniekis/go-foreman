/// <reference types="vitest/config" />
import { defineConfig, type Plugin } from 'vite'
import react from '@vitejs/plugin-react'
import tailwindcss from '@tailwindcss/vite'
import { tanstackRouter } from '@tanstack/router-plugin/vite'
import { fileURLToPath, URL } from 'node:url'

// The server `pnpm dev` talks to: FOREMAN_API=http://127.0.0.1:8080 pnpm dev
const apiTarget = process.env.FOREMAN_API ?? 'http://127.0.0.1:8080'

/**
 * Sonner adds its stylesheet with a <style> element when its module loads,
 * which the server's Content-Security-Policy refuses. The same CSS ships as a
 * file, which src/styles/index.css imports, so the call is taken out.
 */
function sonnerWithoutInlineStyle(): Plugin {
  return {
    name: 'sonner-without-inline-style',
    apply: 'build',
    transform(code, id) {
      if (!/\/sonner\/dist\/index\.m?js$/.test(id)) return
      const out = code.replace(/^__insertCSS\(/m, 'void (')
      if (out === code) this.error('sonner no longer calls __insertCSS; check how it adds its styles')
      return { code: out, map: null }
    },
  }
}

export default defineConfig({
  plugins: [
    tanstackRouter({ target: 'react', autoCodeSplitting: true, routesDirectory: './src/routes', generatedRouteTree: './src/routeTree.gen.ts' }),
    react(),
    tailwindcss(),
    sonnerWithoutInlineStyle(),
  ],
  resolve: { alias: { '@': fileURLToPath(new URL('./src', import.meta.url)) } },
  build: {
    outDir: '../internal/webui/dist',
    emptyOutDir: true,
    sourcemap: false,
    chunkSizeWarningLimit: 1200,
    // Never inline assets as data: URIs; the server's policy allows fonts from 'self' only.
    assetsInlineLimit: 0,
  },
  server: {
    port: 5173,
    proxy: { '/api': { target: apiTarget, changeOrigin: false } },
  },
  test: {
    environment: 'jsdom',
    globals: true,
    setupFiles: ['./src/test/setup.ts'],
    include: ['src/**/*.test.{ts,tsx}'],
    css: false,
    testTimeout: 15_000,
  },
})
