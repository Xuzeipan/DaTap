import test, { before, after } from 'node:test';
import assert from 'node:assert/strict';
import { mkdirSync, mkdtempSync, readFileSync, writeFileSync, rmSync, copyFileSync, existsSync } from 'node:fs';
import { resolve, join } from 'node:path';
import { spawnSync } from 'node:child_process';
import { publishRelease } from './publish-release.mjs';
import { base, sha, verifier, run, inspectPackage, collectRelease, versions } from './release-lib.mjs';

let dir, tool, fixture, config, sig;
before(() => {
  mkdirSync('.private', { recursive: true });
  dir = mkdtempSync(resolve('.private/release-test-'));
  tool = verifier();
  const key = join(dir, 'test.key');
  const generated = spawnSync('pnpm', ['tauri', 'signer', 'generate', '--ci', '-p', '', '-w', key], { encoding: 'utf8' });
  assert.equal(generated.status, 0, 'Fixture key generation failed (output hidden)');
  config = join(dir, 'config.json');
  writeFileSync(config, JSON.stringify({ plugins: { updater: { pubkey: readFileSync(`${key}.pub`, 'utf8').trim() } } }));
  fixture = join(dir, 'artifact');
  sig = `${fixture}.sig`;
  writeFileSync(fixture, 'release fixture');
  const signed = spawnSync('pnpm', ['tauri', 'signer', 'sign', '-f', key, '-p', '', '--app-version', '0.1.0', fixture], { encoding: 'utf8' });
  assert.equal(signed.status, 0, 'Fixture signing failed (output hidden)');
});
after(() => { if (dir) rmSync(dir, { recursive: true, force: true }); });

test('versions and stable endpoint remain synchronized', () => assert.match(versions().version, /^\d+\.\d+\.\d+$/));
test('real Tauri signatures accept correct bytes and reject tampering, wrong version, wrong key, and missing signature', () => {
  const args = [config, fixture, sig, '0.1.0'];
  assert.equal(spawnSync(tool, args).status, 0);
  assert.notEqual(spawnSync(tool, [config, fixture, sig, '0.1.1']).status, 0);
  assert.notEqual(spawnSync(tool, ['src-tauri/tauri.conf.json', fixture, sig, '0.1.0']).status, 0);
  writeFileSync(fixture, 'tampered');
  assert.notEqual(spawnSync(tool, args).status, 0);
  writeFileSync(fixture, 'release fixture');
  assert.notEqual(spawnSync(tool, [config, fixture, `${sig}.missing`, '0.1.0']).status, 0);
});
test('partial release cannot produce a manifest', () => {
  assert.throws(() => collectRelease(dir, 'notes', tool), /Missing package\/signature for darwin-aarch64/);
});
test('macOS package architecture and bundle version are inspected', () => {
  const app = join(dir, 'DaTap.app/Contents');
  mkdirSync(join(app, 'MacOS'), { recursive: true });
  const binary = Buffer.alloc(32); binary.writeUInt32LE(0xfeedfacf); binary.writeUInt32LE(0x100000c, 4);
  writeFileSync(join(app, 'MacOS/datap'), binary);
  writeFileSync(join(app, 'Info.plist'), '<plist><dict><key>CFBundleShortVersionString</key><string>0.1.0</string></dict></plist>');
  const archive = join(dir, 'app.tar.gz');
  run('tar', ['-czf', archive, '-C', dir, 'DaTap.app']);
  assert.equal(inspectPackage('darwin-aarch64', archive, '0.1.0'), sha(binary));
  assert.throws(() => inspectPackage('darwin-x86_64', archive, '0.1.0'), /Wrong architecture/);
  assert.throws(() => inspectPackage('darwin-aarch64', archive, '0.1.1'), /version mismatch/);
});
test('NSIS architecture comes from embedded app, not installer launcher', () => {
  const payload = Buffer.alloc(1024); payload.write('MZ'); payload.writeUInt32LE(128, 60); payload.write('PE\0\0', 128); payload.writeUInt16LE(0x8664, 132); payload.write('0.1.0', 256, 'utf16le');
  const exe = join(dir, 'datap.exe'); const installer = join(dir, 'setup.exe'); const nsi = join(dir, 'fixture.nsi');
  writeFileSync(exe, payload);
  writeFileSync(nsi, `Name "Fixture"\nOutFile "${installer}"\nSection\nSetOutPath "$INSTDIR"\nFile "${exe}"\nSectionEnd\n`);
  run('makensis', ['-V1', nsi]);
  assert.equal(inspectPackage('windows-x86_64', installer, '0.1.0'), sha(payload));
  payload.writeUInt16LE(0x14c, 132); writeFileSync(exe, payload); run('makensis', ['-V1', nsi]);
  assert.throws(() => inspectPackage('windows-x86_64', installer, '0.1.0'), /payload must be Windows x86_64/);
});
test('key setup preserves an existing pair and refuses replacing a missing production key', () => {
  const root = join(dir, 'key-setup');
  mkdirSync(join(root, 'src-tauri'), { recursive: true });
  const cfg = JSON.parse(readFileSync('src-tauri/tauri.conf.json', 'utf8'));
  const cfgPath = join(root, 'src-tauri/tauri.conf.json');
  writeFileSync(cfgPath, JSON.stringify(cfg));
  const script = resolve('scripts/setup-updater-key.mjs');
  let result = spawnSync(process.execPath, [script], { cwd: root, encoding: 'utf8' });
  assert.notEqual(result.status, 0);
  assert.match(result.stderr, /Restore the existing signing key/);
  assert.ok(!existsSync(join(root, '.private/updater.key')));
  cfg.plugins.updater.pubkey = JSON.parse(readFileSync(config, 'utf8')).plugins.updater.pubkey;
  writeFileSync(cfgPath, JSON.stringify(cfg));
  copyFileSync(join(dir, 'test.key'), join(root, '.private/updater.key'));
  copyFileSync(join(dir, 'test.key.pub'), join(root, '.private/updater.key.pub'));
  const original = sha(readFileSync(join(root, '.private/updater.key')));
  result = spawnSync(process.execPath, [script], { cwd: root, encoding: 'utf8' });
  assert.equal(result.status, 0);
  assert.equal(sha(readFileSync(join(root, '.private/updater.key'))), original);
});
function releaseFixture() {
  const manifest = { version: '0.1.1', notes: 'test', platforms: Object.fromEntries(['darwin-aarch64', 'darwin-x86_64', 'windows-x86_64'].map((p) => [p, {}])) };
  const objects = ['a', 'b', 'c'].map((name) => {
    const file = join(dir, name); writeFileSync(file, name);
    return { file, key: `releases/0.1.1/${name}`, sha256: sha(Buffer.from(name)) };
  });
  return { manifest, objects };
}
function mockStore({ publicFailure = false, conflict = false, previous = null, existing = false } = {}) {
  const data = new Map(); const writes = [];
  return {
    writes,
    async latest() { return previous; },
    async exists(key) { return conflict || existing || data.has(key); },
    async read(key) { return conflict ? Buffer.from('wrong bytes') : data.get(key) ?? Buffer.from(key.at(-1)); },
    async put(key, bytes, cache, condition) { writes.push({ key, cache, condition }); data.set(key, bytes); },
    async publicRead(url) { if (publicFailure) throw new Error('anonymous 403'); return data.get(url.slice(base.length + 1)) ?? Buffer.from(url.at(-1)); },
  };
}
test('packages are verified before manifest; cache and create-only conditions are applied', async () => {
  const release = releaseFixture(); const store = mockStore();
  await publishRelease(release, store, store.publicRead);
  assert.equal(store.writes.at(-1).key, 'stable/latest.json');
  assert.equal(store.writes.at(-1).cache, 'public, max-age=60, must-revalidate');
  for (const write of store.writes.slice(0, -1)) { assert.match(write.cache, /31536000, immutable/); assert.deepEqual(write.condition, { ifNoneMatch: '*' }); }
});
test('anonymous 403 never publishes latest', async () => {
  const store = mockStore({ publicFailure: true });
  await assert.rejects(publishRelease(releaseFixture(), store, store.publicRead), /anonymous 403/);
  assert.ok(!store.writes.some((w) => w.key === 'stable/latest.json'));
});
test('immutable conflict refuses overwrite and manifest publication', async () => {
  const store = mockStore({ conflict: true });
  await assert.rejects(publishRelease(releaseFixture(), store, store.publicRead), /different bytes/);
  assert.equal(store.writes.length, 0);
});
test('partial platform manifest and stable downgrade are rejected before any writes', async () => {
  const release = releaseFixture(); delete release.manifest.platforms['darwin-x86_64'];
  let store = mockStore(); await assert.rejects(publishRelease(release, store, store.publicRead), /Incomplete platform/);
  assert.equal(store.writes.length, 0);
  store = mockStore({ previous: { body: '{"version":"0.1.2"}', etag: 'old' } });
  await assert.rejects(publishRelease(releaseFixture(), store, store.publicRead), /advance/); assert.equal(store.writes.length, 0);
});
test('existing identical packages are reused; latest replacement uses its prior ETag', async () => {
  const store = mockStore({ existing: true, previous: { body: '{"version":"0.1.0"}', etag: 'prior-etag' } });
  await publishRelease(releaseFixture(), store, store.publicRead);
  assert.equal(store.writes.length, 1);
  assert.deepEqual(store.writes[0].condition, { ifMatch: 'prior-etag' });
});
