# DaTap 本地发布与更新

当前基线为 0.1.0，不依赖 GitHub Actions。首个带 updater 的版本需要用户手动安装；此前未集成 updater 的旧应用无法自行发现更新。后续稳定版将 package.json、src-tauri/Cargo.toml、src-tauri/tauri.conf.json 三处版本一起提升，例如 0.1.1，不需要大幅跳号。不要修改已有版本的包。

## 用户更新流程

启动时后台检查，不自动下载或退出。托盘「关于 DaTap / 检查更新…」打开小窗口，可查看当前版本、最新版本、更新说明、下载进度与错误。点击下载后，由 Tauri 官方 updater 验证包签名和签名内版本；点击「安装并重启」才安装。Windows NSIS 安装器会接管退出和重启；macOS 安装后重启。

向导打开期间允许下载，但禁止安装；先保存作品并关闭向导，再点安装。向导有未保存修改时关闭会询问，保存进行中禁止关闭。托盘退出也会要求先处理向导，避免绕过保存。关闭更新窗口不取消后台任务，重新打开会恢复状态。断网、403、超时或验签失败可重试，不会自动退出。后台首次检查失败会保留错误供窗口查看。

前端没有 updater、网络、进程或任意文件权限。更新通过 Rust 内固定 HTTPS 源执行，更新命令只授权 updates 窗口，并再次核对窗口标签。发布源：

- 清单：`https://datap-updates.cn-nb2.rains3.com/stable/latest.json`
- S3 endpoint：`https://cn-nb2.rains3.com`
- region：`cn-nb2`，bucket：`datap-updates`
- 固定完整平台集：macOS Apple Silicon、macOS Intel、Windows x64 NSIS。

## 已发布基线

2026-12-10 已使用现有完整发布脚本将 0.1.0 发布到 stable：三平台共 8 个分发对象，以及最后条件写入的 `stable/latest.json`。线上每个文件已全量匿名 HTTPS 下载并与本地 SHA-256 比对；下载所得的三平台更新包已再次验签，签名绑定版本均为 0.1.0。对象清单、哈希和验收边界见 [TEST_RESULTS.md](TEST_RESULTS.md)。

本机 `.env.release` 已配置目标桶的桶级凭证，权限 0600，受 gitignore 保护；未读取实例级或其他桶凭证，未生成新密钥。不要输出该文件内容。上传过程无需调整桶权限：已认证 ListObjectsV2 返回 200，缺失对象 GET 返回 404，已有对象上的 `If-None-Match: *` 和错误 `If-Match` 均实测返回 412，条件写保护未降级。

已有 stable 0.1.0 后不要再次执行同版本 `--upload`，脚本会拒绝。验证线上状态应使用只读 GET；下一次发布必须是实际完成的新版本。此次没有进行 0.1.0 到新版的升级，也没有退出或覆盖安装当前运行的旧应用。

## 密钥备份

本机首次生成的 updater 私钥为项目根目录下 `.private/updater.key`，公钥为 `.private/updater.key.pub`。目录已 gitignore，私钥权限 0600。私钥无口令，依靠本机文件权限和离线加密备份保护；不要发到聊天、提交到 git、上传桶或写入日志。**现在就离线备份这两个文件，并将备份介质加密。丢失私钥后，已安装应用无法信任新私钥签出的更新。**

项目 tauri.conf.json 只保存公钥。`node scripts/setup-updater-key.mjs` 可初始化，已有私钥不会覆盖；已有配置公钥不匹配时拒绝替换；已配置公钥但缺少私钥时要求恢复备份，不会生成不匹配的替代密钥。若恢复备份，先恢复密钥对到相同路径，再运行此命令。

也可从安全环境提供 `TAURI_SIGNING_PRIVATE_KEY`（Tauri 支持密钥内容或文件路径）和 `TAURI_SIGNING_PRIVATE_KEY_PASSWORD`。脚本未设置时使用上述私密文件。不要把密钥放进命令参数。自动构建签名与平台代码签名不同：updater 独立签名不需要 Apple 开发证书。

目前没有 Apple Developer ID / 公证。DMG 首次分发仍可能被 Gatekeeper 拦截，不应宣称已公证或可无提示安装。Windows 也未配置 Authenticode，可能出现 SmartScreen 提示。发布前需在真实目标系统运行验收。

## 本地预检与构建

所有命令都在项目根目录执行。需要 Node 22+、pnpm 10、Rust stable、Xcode Command Line Tools。先：

```bash
pnpm install --frozen-lockfile
node scripts/build-release.mjs darwin-aarch64 --preflight
node scripts/build-release.mjs darwin-x86_64 --preflight
node scripts/build-release.mjs windows-x86_64 --preflight
```

预检或 `--dry-run` 不读取私钥、不构建、不联网发布。缺少工具或 target 会非零退出并列出依赖。Intel Rust target 需要手动添加：

```bash
rustup target add x86_64-apple-darwin
```

Windows 从 Mac 经 cargo-xwin 构建；需安装以下依赖，构建脚本只做预检，不会自动安装：

```bash
cargo install cargo-xwin --locked
brew install llvm@20 lld@20 nsis sevenzip
export PATH="$(brew --prefix llvm@20)/bin:$(brew --prefix lld@20)/bin:$PATH"
rustup target add x86_64-pc-windows-msvc
```

使用 `brew --prefix` 可兼容 Apple Silicon 和 Intel Homebrew 路径。`cargo-xwin` 会在首次交叉编译时下载 Windows SDK / CRT；相关 Microsoft 条款见 <https://go.microsoft.com/fwlink/?LinkId=2086102>。本项目直接运行普通的 `cargo xwin build`，不传入接受条款或跳过交互的参数。若构建工具实际要求用户登录、付费或交互确认且无法继续，再记录具体阻塞。NSIS 打包还可能下载 Tauri 模板、插件和 WebView2 引导程序。可用 `XWIN_CACHE_DIR` 指定 SDK 缓存目录。本项目通过 runner 执行 `cargo xwin build`，不需要 GitHub 或 Windows CI。

环境就绪后分别执行，任何一步失败都不会发布：

```bash
node scripts/build-release.mjs darwin-aarch64
node scripts/build-release.mjs darwin-x86_64
node scripts/build-release.mjs windows-x86_64
```

输出：`releases/<version>/<platform>/`，包含 macOS 的 `DaTap.app.tar.gz`、`.sig`、`DaTap.dmg`、构建收据，或 Windows 的 `DaTap-setup.exe`、`.sig`。目录已 gitignore。脚本拒绝覆盖已有暂存目录，也拒绝复用已有 `src-tauri/target/<target>/release/bundle`，以免混入旧包。重试前把相应旧 bundle 和暂存目录移到项目外备份，然后再运行，切勿删除自己的密钥。

构建后会用与官方 updater 相同的 minisign-verify 库验证签名及其受签名保护的 version 字段。macOS 检查 tar 内可执行文件的 Mach-O 架构和 bundle 版本，并只读挂载 DMG 确认内嵌程序 hash 和版本一致后卸载，Windows 使用 7zz 读取 NSIS 内的 datap.exe 并检查 PE 架构，不能把 NSIS 的 32 位引导器当成应用架构。平台不匹配或无签名直接拒绝暂存。

## 完整发布预演与上传

在项目中写好本次版本的 notes Markdown 文本，再执行：

```bash
node scripts/publish-release.mjs --dry-run release-notes.md
```

只有三平台产物齐全、版本同步、签名正确且架构正确，才在 `releases/<version>/latest.json` 生成候选清单。dry-run 完全不读取云凭证、不发网络请求、不上传。缺任一平台时拒绝，不能为了上线先写半份 latest。

真正发布使用 AWS SDK for JavaScript 的 S3 兼容客户端，不自行实现鉴权。凭证仅从 `AWS_ACCESS_KEY_ID`、`AWS_SECRET_ACCESS_KEY`（以及可选 `AWS_SESSION_TOKEN`）环境变量获取，不读取用户电脑上的默认 AWS 凭证。可以由密码管理器注入，或放到 gitignore 的 `.env.release` 文件并设 0600；不要提交或复制进聊天。

```bash
node --env-file=.env.release scripts/publish-release.mjs --upload release-notes.md
```

执行顺序：完整本地校验 → 读取旧清单与 ETag → 按版本写不可覆盖包和签名 → 每个对象 S3 回读 SHA-256 → 每个对象匿名 HTTPS GET 校验 → 最后条件写入 stable/latest.json → 匿名回读清单。对象已存在时只允许字节相同的重试，绝不覆盖不同内容。清单只允许严格前进版本，通过 If-Match / If-None-Match 防止并发覆盖；雨云若不支持这些条件写，发布会失败，不会退回不受保护写入。

版本包缓存 `public, max-age=31536000, immutable`；清单 `public, max-age=60, must-revalidate`。失败前已上传的版本对象可留作重试，不更新 latest 即不对现有客户端激活。若清单写入成功但最后匿名回读失败，需检查公共权限/缓存，勿直接升版重发。已发布同版本不能重写 stable。

桶需对 `releases/*` 和 `stable/latest.json` 的实际对象允许匿名 GetObject；空桶缺失路径的 403 不能证明实际对象可读。上传角色需具备 GetObject / PutObject，且能准确区分缺失对象的 404 与访问拒绝 403；S3 通常还需桶级 ListBucket 权限（可限制相关 prefix）才能返回缺失对象 404。脚本遇到 403 会停止，不把它当作“对象不存在”。不要把发布凭证、私钥或构建日志上传到桶。

## 验证

```bash
pnpm build
cargo check --manifest-path src-tauri/Cargo.toml
cargo test --manifest-path src-tauri/Cargo.toml --lib
node --test scripts/release.test.mjs
```

脚本测试使用临时生成的测试密钥、合成 Mach-O/PE 和本机 NSIS 安装器样例，测试后自动清理；不会读取生产私钥或云凭证。它们不证明 Windows 成品已构建或 Windows 系统安装已通过。真实安装/重启验收需要未来较新版本和完整桶对象，不能拿当前同版本或空桶冒充升级成功。
