import { existsSync, mkdirSync, chmodSync, readFileSync, writeFileSync } from 'node:fs';
import { spawnSync } from 'node:child_process';

const configPath = 'src-tauri/tauri.conf.json';
const config = JSON.parse(readFileSync(configPath, 'utf8'));
const key = '.private/updater.key';
mkdirSync('.private', { recursive: true, mode: 0o700 });
chmodSync('.private', 0o700);
if (!existsSync(key)) {
  if (config.plugins?.updater?.pubkey) throw new Error('项目已有公钥，请恢复匹配的私钥备份，禁止生成替代密钥 / Restore the existing signing key');
  const result = spawnSync('pnpm', ['tauri', 'signer', 'generate', '--ci', '-p', '', '-w', key], { encoding: 'utf8' });
  if (result.status !== 0) throw new Error('密钥生成失败；输出已隐藏以保护私钥 / Key generation failed; output hidden');
}
if (!existsSync(`${key}.pub`)) throw new Error('缺少已有密钥的公钥，禁止覆盖 / Existing public key missing');
chmodSync(key, 0o600);
const pubkey = readFileSync(`${key}.pub`, 'utf8').trim();
if (config.plugins?.updater?.pubkey && config.plugins.updater.pubkey !== pubkey) throw new Error('公钥不匹配，禁止替换 / Public key mismatch');
config.bundle.createUpdaterArtifacts = true;
config.bundle.windows = { ...config.bundle.windows, nsis: { installMode: 'currentUser' } };
config.plugins = { ...config.plugins, updater: { pubkey, requireSignedVersion: true, endpoints: ['https://datap-updates.cn-nb2.rains3.com/stable/latest.json'], windows: { installMode: 'passive' } } };
writeFileSync(configPath, `${JSON.stringify(config, null, 2)}\n`);
console.log('Updater 密钥已保存在 .private/updater.key (0600)；请离线备份私钥和公钥。未显示密钥内容。');
