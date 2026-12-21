// SPDX-License-Identifier: GPL-2.0-or-later
import { defineConfig } from 'vitest/config';

export default defineConfig({
	define: { __TGD_BUILD__: JSON.stringify('test') },
	test: {
		include: ['src/**/*.test.{ts,tsx}', 'server/**/*.test.ts', 'standin/**/*.test.ts', 'scripts/**/*.test.ts'],
		// Page tests opt into a DOM with `// @vitest-environment happy-dom`.
		environmentOptions: { happyDOM: { url: 'http://localhost/' } },
		// Every file runs in its own worker with its own modules, so the
		// fixtures' in-memory state is never shared between files.
		isolate: true,
		// No test may reach the network, not even after it ends.
		setupFiles: ['src/test/no-network.ts'],
		// Page tests render whole pages; on a busy machine (a full run, the
		// e2e harness, other work on the host) one can take longer than the
		// default five seconds while it passes in two alone.
		testTimeout: 15_000,
	},
});
