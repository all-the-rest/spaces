import { defineConfig } from 'vitest/config';
import { svelte } from '@sveltejs/vite-plugin-svelte';

export default defineConfig({
  plugins: [svelte()],
  build: {
    outDir: 'dist',
    emptyOutDir: true,
    target: 'es2022'
  },
  test: {
    include: ['src/tests/**/*.test.ts'],
    environment: 'node'
  }
});
