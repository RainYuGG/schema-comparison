import { defineConfig } from 'vite'
export default defineConfig({
  build: {
    rollupOptions: {
      onwarn(warning, warn) {
        // The Explorer runs client-side. Ant Design also ships React Server directives.
        if (warning.code === 'MODULE_LEVEL_DIRECTIVE' && warning.message.includes('use client')) return
        warn(warning)
      },
    },
  },
})
