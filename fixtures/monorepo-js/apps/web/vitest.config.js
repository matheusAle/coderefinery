import { defineConfig } from 'vitest/config';

// Two projects over the same files: `unit` runs in node, `dom` in jsdom.
// test/price.test.js is shared and runs in both; render.dom.test.js is dom only.
export default defineConfig({
  test: {
    projects: [
      {
        test: {
          name: 'unit',
          environment: 'node',
          include: ['test/**/*.test.js'],
          exclude: ['test/**/*.dom.test.js'],
        },
      },
      {
        test: {
          name: 'dom',
          environment: 'jsdom',
          include: ['test/**/*.test.js'],
        },
      },
    ],
  },
});
