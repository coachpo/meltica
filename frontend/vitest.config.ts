import path from 'node:path';
import { defineConfig } from 'vitest/config';

export default defineConfig({
  test: {
    environment: 'jsdom',
    env: { NEXT_PUBLIC_API_URL: 'http://127.0.0.1:8880' },
    globals: true,
    setupFiles: ['./vitest.setup.ts'],
    css: false,
    exclude: ['tests/**', 'node_modules/**'],
  },
  resolve: {
    alias: {
      '@': path.resolve(__dirname, './src'),
    },
  },
});
