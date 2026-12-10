import { readFileSync, readdirSync, existsSync, mkdtempSync, rmdirSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { resolve, join } from 'node:path';
import { spawnSync } from 'node:child_process';
import { createHash } from 'node:crypto';

export const base = 'https://datap-updates.cn-nb2.rains3.com';
export const endpoint = 'https://cn-nb2.rains3.com';
export const region = 'cn-nb2';
export const bucket = 'datap-updates';
export const matrix = {
  'darwin-aarch64': { target: 'aarch64-apple-darwin', package: 'DaTap.app.tar.gz', installer: 'DaTap.dmg' },
  'darwin-x86_64': { target: 'x86_64-apple-darwin', package: 'DaTap.app.tar.gz', installer: 'DaTap.dmg' },
  'windows-x86_64': { target: 'x86_64-pc-windows-msvc', package: 'DaTap-setup.exe' },
};
export function assert(value, message) { if (!value) throw new Error(message); }
export function run(command, args, options = {}) {
  const result = spawnSync(command, args, { encoding: 'utf8', maxBuffer: 512 * 1024 * 1024, ...options });
  assert(result.status === 0, `${command} failed: ${result.error?.message ?? (result.stderr || result.stdout || '').toString().slice(-3000)}`);
  return result.stdout;
}
export function versions() {
  const config = JSON.parse(readFileSync('src-tauri/tauri.conf.json', 'utf8'));
  const pkg = JSON.parse(readFileSync('package.json', 'utf8'));
  const cargo = readFileSync('src-tauri/Cargo.toml', 'utf8').match(/^version = "([^"]+)"/m)?.[1];
  assert(/^\d+\.\d+\.\d+$/.test(pkg.version), 'Stable version must be x.y.z');
  assert(pkg.version === config.version && pkg.version === cargo, 'package.json / Cargo.toml / tauri.conf.json version mismatch');
  assert(config.bundle.createUpdaterArtifacts === true && config.plugins.updater.requireSignedVersion === true, 'Updater artifacts and version-bound signatures must be enabled');
  assert(config.plugins.updater.endpoints?.[0] === `${base}/stable/latest.json`, 'Unexpected updater endpoint');
  return { version: pkg.version, config };
}
export function filesUnder(path) {
  return readdirSync(path, { withFileTypes: true }).flatMap((entry) => entry.isDirectory() ? filesUnder(join(path, entry.name)) : [join(path, entry.name)]);
}
export function sha(bytes) { return createHash('sha256').update(bytes).digest('hex'); }
export function peArchitecture(bytes) {
  assert(bytes.length > 64 && bytes.toString('ascii', 0, 2) === 'MZ', 'Not a PE executable');
  const offset = bytes.readUInt32LE(60);
  assert(offset + 6 <= bytes.length && bytes.toString('ascii', offset, offset + 4) === 'PE\0\0', 'Invalid PE header');
  return bytes.readUInt16LE(offset + 4);
}
export function machoArchitecture(bytes) {
  assert(bytes.length > 8 && bytes.readUInt32LE(0) === 0xfeedfacf, 'Expected a thin 64-bit Mach-O binary');
  return bytes.readUInt32LE(4);
}
export function verifier() {
  run('cargo', ['build', '--quiet', '--locked', '--manifest-path', 'scripts/verifier/Cargo.toml', '--target-dir', 'src-tauri/target/release-tools']);
  return resolve('src-tauri/target/release-tools/debug/datap-release-verifier');
}
export function verifySignature(tool, artifact, signature, version) {
  run(tool, ['src-tauri/tauri.conf.json', artifact, signature, version]);
}
export function inspectPackage(platform, artifact, version) {
  if (platform.startsWith('darwin-')) {
    const paths = run('tar', ['-tzf', artifact]).trim().split('\n');
    const binary = paths.find((p) => /(^|\/)DaTap.app\/Contents\/MacOS\/datap$/.test(p));
    const plist = paths.find((p) => /(^|\/)DaTap.app\/Contents\/Info.plist$/.test(p));
    assert(binary && plist, 'macOS package missing app executable or Info.plist');
    const bytes = run('tar', ['-xzOf', artifact, binary], { encoding: 'buffer' });
    assert(machoArchitecture(bytes) === (platform === 'darwin-aarch64' ? 0x100000c : 0x1000007), `Wrong architecture: ${platform}`);
    const xml = run('tar', ['-xzOf', artifact, plist]);
    assert(xml.match(/<key>CFBundleShortVersionString<\/key>\s*<string>([^<]+)<\/string>/)?.[1] === version, 'macOS bundle version mismatch');
    return sha(bytes);
  }
  const list = run('7zz', ['l', '-slt', artifact]);
  assert(list.includes('Type = Nsis'), 'Windows package must be NSIS');
  const names = [...list.matchAll(/^Path = (.+)$/gm)].map((m) => m[1].trim()).filter((p) => /(^|[\\/])datap\.exe$/i.test(p));
  assert(names.length === 1, 'NSIS package must contain exactly one datap.exe');
  const bytes = run('7zz', ['e', '-so', artifact, names[0]], { encoding: 'buffer' });
  assert(peArchitecture(bytes) === 0x8664, 'NSIS app payload must be Windows x86_64');
  const utf16 = bytes.toString('utf16le');
  assert(utf16.includes(version), 'Windows payload does not contain release version');
  return sha(bytes);
}
export function inspectDmg(installer, expectedBinaryHash, version) {
  const mount = mkdtempSync(join(tmpdir(), 'datap-dmg-'));
  let mounted = false;
  try {
    run('hdiutil', ['attach', '-readonly', '-nobrowse', '-mountpoint', mount, installer]);
    mounted = true;
    const app = join(mount, 'DaTap.app/Contents');
    assert(sha(readFileSync(join(app, 'MacOS/datap'))) === expectedBinaryHash, 'DMG app differs from updater package');
    const actualVersion = run('plutil', ['-extract', 'CFBundleShortVersionString', 'raw', join(app, 'Info.plist')]).trim();
    assert(actualVersion === version, 'DMG version mismatch');
  } finally {
    if (mounted) run('hdiutil', ['detach', mount]);
    rmdirSync(mount);
  }
}
export function collectRelease(root, notes, tool = verifier()) {
  const { version } = versions();
  assert(typeof notes === 'string' && notes.trim(), 'Release notes required');
  const platforms = {};
  const objects = [];
  for (const [platform, spec] of Object.entries(matrix)) {
    const dir = join(root, platform);
    const artifact = join(dir, spec.package);
    const signature = `${artifact}.sig`;
    assert(existsSync(artifact) && existsSync(signature), `Missing package/signature for ${platform}`);
    verifySignature(tool, artifact, signature, version);
    const binaryHash = inspectPackage(platform, artifact, version);
    const names = [spec.package, `${spec.package}.sig`];
    if (spec.installer) {
      const installer = join(dir, spec.installer);
      assert(existsSync(installer), `Missing DMG for ${platform}`);
      const receipt = JSON.parse(readFileSync(join(dir, 'build.json'), 'utf8'));
      assert(receipt.version === version && receipt.target === spec.target && receipt.packageSha256 === sha(readFileSync(artifact)) && receipt.installerSha256 === sha(readFileSync(installer)), 'DMG/build receipt mismatch');
      inspectDmg(installer, binaryHash, version);
      names.push(spec.installer);
    }
    for (const name of names) {
      const file = join(dir, name);
      const key = `releases/${version}/${platform}/${name}`;
      objects.push({ file, key, sha256: sha(readFileSync(file)) });
    }
    platforms[platform] = { signature: readFileSync(signature, 'utf8').trim(), url: `${base}/releases/${version}/${platform}/${spec.package}` };
  }
  return { manifest: { version, notes: notes.trim(), pub_date: new Date().toISOString(), platforms }, objects };
}
