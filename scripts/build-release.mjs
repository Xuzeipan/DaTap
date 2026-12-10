import { existsSync, mkdirSync, copyFileSync, readFileSync, writeFileSync, rmSync } from 'node:fs';
import { resolve, join } from 'node:path';
import { spawnSync } from 'node:child_process';
import { assert, run, versions, matrix, filesUnder, sha, verifier, verifySignature, inspectPackage, inspectDmg } from './release-lib.mjs';

function main() {
  const args = process.argv.slice(2);
  assert(args.every((a) => a === '--preflight' || a === '--dry-run' || matrix[a]), 'Usage: build-release.mjs <darwin-aarch64|darwin-x86_64|windows-x86_64> [--preflight|--dry-run]');
  const platform = args.find((a) => matrix[a]);
  assert(platform, 'Select one platform');
  const spec = matrix[platform];
  const { version } = versions();
  const windows = platform.startsWith('windows');
  const required = windows ? ['pnpm', 'cargo', 'rustup', 'cargo-xwin', 'clang-cl', 'llvm-lib', 'lld-link', 'llvm-rc', 'makensis', '7zz'] : ['pnpm', 'cargo', 'rustup', 'xcrun', 'hdiutil', 'tar'];
  const missing = required.filter((cmd) => spawnSync('/usr/bin/which', [cmd], { stdio: 'ignore' }).status !== 0);
  const targets = run('rustup', ['target', 'list', '--installed']).trim().split('\n');
  if (!targets.includes(spec.target)) missing.push(`Rust target ${spec.target} (rustup target add ${spec.target})`);
  if (missing.length) {
    console.error(`缺少 / Missing:\n${missing.map((s) => `  ${s}`).join('\n')}\n`);
    if (windows) console.error('准备命令（手动执行，可能下载 Windows SDK）：\ncargo install cargo-xwin --locked\nbrew install llvm@20 lld@20 nsis sevenzip\nexport PATH="$(brew --prefix llvm@20)/bin:$(brew --prefix lld@20)/bin:$PATH"\nrustup target add x86_64-pc-windows-msvc\nMicrosoft 工具条款：https://go.microsoft.com/fwlink/?LinkId=2086102');
    process.exitCode = 1; return;
  }
  const out = resolve('releases', version, platform);
  const command = ['tauri', 'build', '--ci', '--target', spec.target, '--bundles', windows ? 'nsis' : 'app,dmg'];
  if (windows) command.push('--runner', resolve('scripts/xwin-runner.sh'));
  if (args.includes('--preflight') || args.includes('--dry-run')) {
    console.log(`工具预检通过。将执行 pnpm ${command.join(' ')}\n输出：${out}\n未读取私钥，未构建，未上传。`); return;
  }
  assert(!existsSync(out), 'Version/platform output already exists; refusing to overwrite');
  const env = { ...process.env };
  if (!env.TAURI_SIGNING_PRIVATE_KEY) {
    const key = resolve('.private/updater.key');
    assert(existsSync(key), 'Missing updater key; run node scripts/setup-updater-key.mjs');
    env.TAURI_SIGNING_PRIVATE_KEY = key;
    env.TAURI_SIGNING_PRIVATE_KEY_PASSWORD ??= '';
  }
  const bundle = resolve('src-tauri/target', spec.target, 'release/bundle');
  assert(!existsSync(bundle), `旧 bundle 目录会混入历史包，请先移走后重试 / Move old bundle directory first: ${bundle}`);
  const result = spawnSync('pnpm', command, { env, stdio: 'inherit' });
  assert(result.status === 0, 'Tauri build failed; no staged release created');
  const all = filesUnder(bundle);
  const artifact = all.filter((p) => windows ? p.endsWith('-setup.exe') : p.endsWith('.app.tar.gz'));
  const dmg = windows ? [] : all.filter((p) => p.endsWith('.dmg'));
  assert(artifact.length === 1 && (windows || dmg.length === 1), 'Missing or ambiguous bundle output');
  const tool = verifier();
  verifySignature(tool, artifact[0], `${artifact[0]}.sig`, version);
  const binaryHash = inspectPackage(platform, artifact[0], version);
  if (!windows) inspectDmg(dmg[0], binaryHash, version);
  mkdirSync(out, { recursive: true });
  try {
    const target = join(out, spec.package);
    copyFileSync(artifact[0], target);
    copyFileSync(`${artifact[0]}.sig`, `${target}.sig`);
    if (!windows) {
      copyFileSync(dmg[0], join(out, spec.installer));
      writeFileSync(join(out, 'build.json'), JSON.stringify({ version, target: spec.target, packageSha256: sha(readFileSync(target)), installerSha256: sha(readFileSync(dmg[0])) }, null, 2));
    }
  } catch (error) { rmSync(out, { recursive: true, force: true }); throw error; }
  console.log(`已验签并暂存 / Verified and staged: ${out}`);
}
try { main(); } catch (error) { console.error(error.message); process.exitCode = 1; }
