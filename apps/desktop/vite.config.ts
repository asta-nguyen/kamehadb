/// <reference types="vitest/config" />
import { defineConfig } from 'vite';
import react from '@vitejs/plugin-react';
import tailwindcss from '@tailwindcss/vite';
import path from 'path';
import { execSync } from 'child_process';
import { readFileSync } from 'fs';

// Derive the app version from the latest git tag so the UI stays in sync
// with GitHub releases instead of a hardcoded package.json value.
function getAppVersion(): string {
  try {
    return execSync('git describe --tags --always', { encoding: 'utf-8' }).trim();
  } catch {
    return 'dev';
  }
}

// Read the desktop package version, which the bump-version workflow keeps in
// step with each release. The update checker falls back to it when git cannot
// describe the build, so that fallback never drifts from the real release.
function getPackageVersion(): string {
  const pkg = JSON.parse(readFileSync(path.resolve(__dirname, 'package.json'), 'utf-8')) as { version: string };
  return pkg.version;
}

export default defineConfig({
  assetsInclude: ['**/*.svg'],
  plugins: [react(), tailwindcss()],
  define: {
    __APP_VERSION__: JSON.stringify(getAppVersion()),
    __APP_PACKAGE_VERSION__: JSON.stringify(getPackageVersion()),
  },
  test: {
    include: ['src/**/*.test.{ts,tsx}'],
  },
  clearScreen: false,
  resolve: {
    alias: {
      '@': path.resolve(__dirname, './src'),
    },
  },
  server: {
    port: 1420,
    strictPort: true,
  },
});
