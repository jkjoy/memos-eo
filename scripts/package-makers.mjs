import { cpSync, existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { join, relative, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

// Produce a standalone project even when the builder isolates cloud-functions/.
const root = fileURLToPath(new URL('../', import.meta.url));
const site = resolve(root, 'build/makers');
const fn = join(site, 'cloud-functions');
const backend = join(fn, '_memos');
const dist = join(root, 'server/frontend/dist');
if (!existsSync(join(dist, 'assets')) || !readFileSync(join(dist, 'index.html'), 'utf8').includes('/assets/')) {
  throw new Error('Run pnpm release in web/ before packaging.');
}
if (existsSync(site)) throw new Error('Move the previous build/makers directory aside before packaging again.');
mkdirSync(backend, { recursive: true });
cpSync(dist, join(site, 'public'), { recursive: true });
// CLI uploads only .edgeone, not db/migrations. Apply SQL once in the console.
cpSync(join(root, 'db/migrations'), join(site, 'db/migrations'), { recursive: true });
writeFileSync(join(site, 'edgeone.json'), JSON.stringify({ outputDirectory: 'public', installCommand: 'npm ci --ignore-scripts --prefix blob-service' }, null, 2));
cpSync(join(root, 'cloud-functions/objects'), join(fn, 'objects'), { recursive: true });
for (const file of ['src', 'package.json', 'package-lock.json']) {
  cpSync(join(root, 'blob-service', file), join(site, 'blob-service', file), { recursive: true });
}
for (const file of ['go.sum', 'index.go']) cpSync(join(root, 'cloud-functions', file), join(fn, file));
const mod = readFileSync(join(root, 'cloud-functions/go.mod'), 'utf8');
writeFileSync(join(fn, 'go.mod'), mod.replace('=> ..', '=> ./_memos'));
for (const file of ['go.mod', 'go.sum', 'LICENSE']) cpSync(join(root, file), join(backend, file));
for (const dir of ['core', 'filter', 'internal', 'markdown', 'proto', 'provider', 'server', 'store']) {
  cpSync(join(root, dir), join(backend, dir), {
    recursive: true,
    filter(src) {
      const path = relative(root, src).replaceAll('\\', '/');
      return !path.endsWith('_test.go') && !/(^|\/)(testdata|test|node_modules|\.git)(\/|$)/.test(path) &&
        !/^store\/db\/mysql(\/|$)/.test(path) && !/^proto\/(api|store)(\/|$)/.test(path) &&
        !/(^|\/)\.env/.test(path);
    },
  });
}
console.log(`Makers project: ${site}`);
