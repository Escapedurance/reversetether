import { readdirSync, rmSync, mkdtempSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join, resolve } from 'node:path';
import { spawnSync } from 'node:child_process';
import { fileURLToPath } from 'node:url';
import { build } from 'esbuild';

const root = resolve(dirname(fileURLToPath(import.meta.url)), '..');
const testDir = join(root, 'tests');
const entries = readdirSync(testDir)
  .filter((f) => f.endsWith('.test.ts'))
  .map((f) => join(testDir, f));

if (entries.length === 0) {
  console.error('No *.test.ts files found in web/tests');
  process.exit(1);
}

const outDir = mkdtempSync(join(tmpdir(), 'rvt-web-tests-'));
try {
  await build({
    entryPoints: entries,
    outdir: outDir,
    bundle: true,
    format: 'esm',
    platform: 'node',
    target: 'node20',
    outExtension: { '.js': '.mjs' },
  });

  const compiled = readdirSync(outDir)
    .filter((f) => f.endsWith('.mjs'))
    .map((f) => join(outDir, f));

  const res = spawnSync(process.execPath, ['--test', ...compiled], {
    stdio: 'inherit',
  });
  process.exit(res.status ?? 1);
} finally {
  rmSync(outDir, { recursive: true, force: true });
}
