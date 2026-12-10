# 初始实施验证记录

日期：2026-12-10。本轮起始 git status 干净，没有发现 AGENTS.md、ROADMAP.md 或旧 TEST_RESULTS.md；新增本记录和路线图。应用版本三处均保持 0.1.0。

## 已实测

- `pnpm build`：TypeScript 与 Vite 三页面构建通过。
- `cargo check --manifest-path src-tauri/Cargo.toml`：通过；第三方旧依赖 `block 0.1.6` 存在 future-incompatibility 提醒。
- `cargo test --locked --manifest-path src-tauri/Cargo.toml --lib`：2 项通过。16 个并发检查请求只启动 1 个任务；已下载包和安装/下载任务不会被重新检查覆盖，失败后可重试。
- `node --test scripts/release.test.mjs`：11 项通过。真实 Tauri CLI 生成独立测试密钥和签名；正确包接受，篡改、错版本、错公钥、缺签名均拒绝。测试结束删除临时密钥及 NSIS/PE/Mach-O 样例。
- 架构测试：tar 内 ARM Mach-O 被接受，误当 Intel 被拒绝；NSIS 内嵌 x64 PE 被接受，x86 PE 被拒绝。
- 发布顺序测试：包回读与匿名回读完成后才写 latest；匿名 403、不可变对象冲突、平台缺失、降级均不写 latest；旧 ETag 条件替换和包/清单缓存值正确。
- macOS ARM 完整 `tauri build --ci --target aarch64-apple-darwin --bundles app,dmg` 成功，DMG、app.tar.gz、签名实际生成并验证。首次前台构建被 60 秒调用上限中断，随后后台重试成功；不是源码编译失败。最终源码于本轮完成第二次构建、验签、架构与 DMG 检查，退出码 0。产物在 `releases/0.1.0/darwin-aarch64/`，仅保留正式分发文件和构建收据。
- 真实 DMG 只读挂载，内嵌应用与已签名 tar 的 binary SHA-256 和版本一致；故意提供错误 hash 时拒绝，卷卸载完成。
- Ego Browser 受控 IPC 替身验证：460×520 和 380×440 下页面正常，无横向溢出；下载任务按钮锁定、仅发起一次下载、50% 进度值正确；下载完成显示安装重启按钮，向导阻止安装错误可见。截图已人工检查。它不证明桌面桥接、系统对话框或真实安装已通过。
- 向导受控 IPC 交互：未保存关闭并取消后 destroy=0；保存中关闭不再弹框且 destroy=0；保存时继续编辑后仍需要丢弃确认；再次保存后关闭 destroy=1。未写应用真实宠物目录。
- `node scripts/publish-release.mjs --dry-run release-notes.md`：预期退出码 1，明确报缺少 darwin-x86_64 包/签名；未生成 `releases/0.1.0/latest.json`，没有上传。
- `pnpm install --frozen-lockfile` 与 `git diff --check`：通过。
- 真实匿名 `GET https://datap-updates.cn-nb2.rains3.com/stable/latest.json`：HTTP 403，未读凭证、未执行上传或写清单。

## 预检结果与限制

- macOS ARM：工具和 Rust target 预检通过。
- macOS Intel：缺 `x86_64-apple-darwin` Rust target；未构建。
- Windows：已有 makensis、7zz；缺 cargo-xwin、clang-cl、llvm-lib、lld-link、llvm-rc、`x86_64-pc-windows-msvc` Rust target。预检非零退出并打印准确安装命令，未执行大规模系统安装，未构建 Windows 成品。
- 无本轮提供的 S3 发布凭证；未访问任何真实凭证文件。实际对象匿名读取、S3 条件写兼容性与上传仍未验证。
- 原 release Actions 已移除，无其他工作流改动。`.private` 和 `releases` 被忽略，私钥权限 0600，未输出或提交。
- 构建另有既存 identifier `com.datap.app` 以 `.app` 结尾的提醒，为保持应用身份未改动。尚未执行真实桌面升级/重启，也未验证 macOS/Windows 安装器在目标系统的运行表现；需完整桶对象、较新版本和相应系统。无 Apple Developer ID / 公证或 Windows Authenticode。

## 续建与平台构建记录

日期：2026-12-10。续建开始时工作树已有未提交改动，且 `releases/0.1.0/darwin-aarch64/` 已有 ARM 交付包；续建只新增 Intel 包，没有覆盖 ARM 文件。

- 依赖检查后复用已安装的 `llvm@20 20.1.8`、NSIS 3.13、sevenzip 26.06；添加缺失的 Rust targets `x86_64-apple-darwin` 与 `x86_64-pc-windows-msvc`、`cargo-xwin 0.24.2` 和 `lld@20 20.1.8`。未重复安装已存在的 NSIS、sevenzip 或 LLVM。
- `node scripts/build-release.mjs darwin-x86_64`：成功。内置 `pnpm build`（TypeScript/Vite）通过，Intel Rust release 编译通过；仅有既存依赖 `block 0.1.6` 的 future-incompatibility 提醒。构建脚本验签成功，并通过 x86_64 Mach-O 架构、bundle 版本和 DMG 内应用 hash 一致性检查。
- Intel 正式包位于 `releases/0.1.0/darwin-x86_64/`：`DaTap.app.tar.gz` SHA-256 `f43a9637cc0ffdf2bca7bfada7c600f2ffbfd6883dcf3e599894a406a5688e6d`；DMG SHA-256 `9c642cdaf2e5c332130dba956508cbf3d280a3499f0cc6b5756a71c33b9bb603`。同目录含 `.sig` 与 `build.json`。
- ARM 包构建前后 SHA-256 一致：tar `951e27f2fcd22af605400c0958dd26ce246c5c17af2800f082900cd5f49f0cb2`；DMG `593f7d3be571693eb2053ee0eed3d35e1c56faf0c868c1f5d24dcce381a4fa9f`。
- Intel 与 Windows 的 release 工具预检均通过（Windows 预检时 PATH 指向现有 LLVM/LLD 20）。Windows Rust target、cargo-xwin、编译器/链接器、NSIS、7zz 均可用。
- 该阶段尚未启动 Windows 实际构建。当时把工具条款说明误当成额外构建前置条件；随后用户明确授权继续。实际运行 cargo-xwin 时未要求登录、付费或交互确认，完成记录见下文。
- 本次续建没有重跑 Rust 单元测试或 `scripts/release.test.mjs`；上述结果仍是“初始实施验证记录”中的既有运行记录。没有访问云凭证、读取真实凭证文件、执行发布或写入线上清单。
- 更新交互代码检查结果：有更新时一次点击启动下载；下载及验签完成后才显示“安装并重启”，只有用户再次点击才调用安装，因此满足一键开始下载、用户确认后安装的要求。没有修改这一交互。桌面真实安装/重启仍未验收。

## Windows 交叉构建与完整发布预演

日期：2026-12-10。按用户授权在 Mac 上完成 `windows-x86_64` 构建和三平台本地发布预演。整个过程保留了原有 ARM / Intel 包及用户已有的源码改动。

- 使用 `llvm@20` 与 `lld@20` 的 Homebrew bin 目录补入 PATH 后，`node scripts/build-release.mjs windows-x86_64 --preflight` 通过。首次预检只因版本化 LLVM 命令目录未在 PATH 中而报缺；未重复安装已有工具。
- `node scripts/build-release.mjs windows-x86_64`：成功。前端 `pnpm build` 通过；cargo-xwin 0.24.2 下载 MSVC CRT（52 秒）并完成 `x86_64-pc-windows-msvc` release 编译，随后由 NSIS 3.13 打包。实际工具没有要求登录、付费或交互确认，也未使用接受条款或跳过交互的参数。
- 编译日志包含 LNK4099（SDK CRT 库没有附带对应 PDB）、Tauri 对 Mac 交叉编译的实验性提示，以及 `-OUTPUTCHARSET` 平台提示；均为警告，构建退出码为 0。Tauri 在 Mac 上跳过 Windows Authenticode 安装器签名，本项目没有 Authenticode 证书/签名命令；这与独立的 updater 签名不同。
- NSIS 交付文件：`releases/0.1.0/windows-x86_64/DaTap-setup.exe`（7,680,413 bytes，SHA-256 `730cd4b82006c95c6eb25ec277fd6ee4031431dc0ac64743990dcdba559c49ce`）及 `.sig`（432 bytes，SHA-256 `15f5cd2d242b9f03e670c59f5c6e1bdbdb7b4991a0f9f51284e3a1a29077a22a`）。
- 构建脚本和完整 dry run 均使用 minisign-verify 验证安装器 updater 签名及签名绑定的版本 `0.1.0`。7zz 确认为 `Type = Nsis`，从安装器中提取唯一的 `datap.exe` 后检查到 PE machine `0x8664`（x64），载荷 19,033,088 bytes，版本字符串匹配。没有把 NSIS 32 位 stub 当作应用架构。
- `node scripts/publish-release.mjs --dry-run release-notes.md`：退出码 0，校验三平台共 8 个对象（含两套 macOS DMG）、所有签名、版本和架构，并生成候选 `releases/0.1.0/latest.json`。没有读取云凭证、发起网络请求或上传到真实桶；保留现有 `release-notes.md`。
- ARM / Intel 的 tar 和 DMG SHA-256 与此前记录完全相同。`node --check scripts/build-release.mjs` 与 `git diff --check` 通过。本轮没有重跑 Rust 单元测试或 `node --test scripts/release.test.mjs`；Windows 成品通过真实构建内置验签、PE 架构检查和完整 dry run 验证。未在 Windows 主机验证安装、运行或升级；Windows Authenticode 与 SmartScreen 信任仍未配置。

## 0.1.0 真实雨云发布与独立复核

日期：2026-12-10。以下为本轮实际执行结果，取代前文「尚未上传」「清单 403」等历史状态。版本三处仍为 0.1.0，复用现有三平台成品，没有重建或升版。起始源码 HEAD 为 `8f4e5b9537bba9cb62cda13185f10939428ef110`，工作树含既有未提交 updater 改动；本轮未提交、打 tag 或推送 GitHub，现有 `v0.1.0` tag 不代表这些未提交修改。

### 凭证与发布执行

- 仅在已登录的雨云目标桶信息页面揭示目标桶的两项凭证，并重新隐藏。未读取实例级或其他桶凭证，未重新生成密钥。凭证未进入工具输出、命令参数、对话或 git。
- 页面 blob 下载与下载目录控制接口不可用，页面向本机回传请求也失败；改用子进程内存捕获，再由仅监听 127.0.0.1 的临时内存下载服务，经 `alma iab download` 保存。本机 `.env.release` 最终位于项目根目录，权限 0600，`git check-ignore .env.release` 确认被忽略。中文路径 URL 编码曾导致文件短暂下载到误建目录，已移回项目并清除误建空目录；此后工具均在项目私密目录操作。临时通道已关闭。
- `TMPDIR="$PWD/.private" node --env-file=.env.release scripts/publish-release.mjs --upload release-notes.md`：退出码 0。完整本地验签、架构及 DMG 检查通过；按顺序上传 8 个分发对象、逐个 S3 回读 SHA-256、逐个匿名 HTTPS 全量回读比对，最后条件写入 stable 清单并匿名回读。没有降级为无条件覆盖，没有将 403 当成不存在，也无需修改桶权限或发布脚本。
- 临时验证脚本独立重新下载全部 8 个对象和 stable 清单。所有匿名 GET 均为 200，文件字节数和 SHA-256 与本地一致。三份匿名下载的更新包使用与官方 updater 相同的 minisign-verify 库再次验签，签名绑定版本均为 0.1.0；清单内签名与 `.sig` 一致，平台 URL 与目标桶匹配。验证下载及临时脚本在完成后清理。

### 已上传对象

公共前缀为 `https://datap-updates.cn-nb2.rains3.com/`。以下 9 个对象是本次实际发布内容；未上传凭证、私钥、构建日志或 `build.json` 收据。

| 对象 key | bytes | SHA-256 |
| --- | ---: | --- |
| `releases/0.1.0/darwin-aarch64/DaTap.app.tar.gz` | 10685407 | `951e27f2fcd22af605400c0958dd26ce246c5c17af2800f082900cd5f49f0cb2` |
| `releases/0.1.0/darwin-aarch64/DaTap.app.tar.gz.sig` | 420 | `33e2b60f28e6d4c18f4bb6d06b8e5d5fbc25e55e047e8a46fe678366ffdb4476` |
| `releases/0.1.0/darwin-aarch64/DaTap.dmg` | 11976589 | `593f7d3be571693eb2053ee0eed3d35e1c56faf0c868c1f5d24dcce381a4fa9f` |
| `releases/0.1.0/darwin-x86_64/DaTap.app.tar.gz` | 10747377 | `f43a9637cc0ffdf2bca7bfada7c600f2ffbfd6883dcf3e599894a406a5688e6d` |
| `releases/0.1.0/darwin-x86_64/DaTap.app.tar.gz.sig` | 420 | `b2227e2308f6fd7a8cb066433a4b80c5f51206637b3f3194db01b217eddefc5e` |
| `releases/0.1.0/darwin-x86_64/DaTap.dmg` | 12069666 | `9c642cdaf2e5c332130dba956508cbf3d280a3499f0cc6b5756a71c33b9bb603` |
| `releases/0.1.0/windows-x86_64/DaTap-setup.exe` | 7680413 | `730cd4b82006c95c6eb25ec277fd6ee4031431dc0ac64743990dcdba559c49ce` |
| `releases/0.1.0/windows-x86_64/DaTap-setup.exe.sig` | 432 | `15f5cd2d242b9f03e670c59f5c6e1bdbdb7b4991a0f9f51284e3a1a29077a22a` |
| `stable/latest.json` | 2342 | `c330eea355ceba8e40b74709b2976b634a4478f455e645432fe20a399af99ce9` |

### 真实 S3 兼容与安全条件验证

- 已认证 `ListObjectsV2`，prefix 为 `releases/0.1.0/`：HTTP 200，正好 8 个版本对象。
- 已认证 GET 不存在的版本对象：HTTP 404。没有把未授权的 403 当作不存在。
- 对已存在的 Windows `.sig` 提交 `If-None-Match: *`：HTTP 412；对同一对象提交故意不匹配的 `If-Match`：HTTP 412。两次测试均只携带原对象相同字节及缓存头，服务器实际拒绝写入，未覆盖版本文件或清单。
- 版本对象缓存头均为 `public, max-age=31536000, immutable`；stable 清单为 `public, max-age=60, must-revalidate`。
- S3 与匿名 HTTPS 所读 stable 清单与本地候选完全一致，版本 0.1.0，完整包含 `darwin-aarch64`、`darwin-x86_64`、`windows-x86_64`。
- `TMPDIR="$PWD/.private" node --test scripts/release.test.mjs`：本轮重新运行 11/11 通过，0 失败、0 跳过。包含真实测试签名、篡改拒绝、403 阻止发布、不可变对象冲突、版本前进、ETag 条件替换等用例。`git diff --check` 通过。本轮未修改应用源码，未重复执行 Rust/前端构建，沿用前面实际构建的交付文件。

### 验收边界

- 当前运行进程来自 `/Applications/DaTap.app/Contents/MacOS/datap`，安装版本为 0.1.0；只读比较显示其二进制 SHA-256 与本次已发布 ARM 更新包内的程序不同。未退出、重启、覆盖安装或操作其用户数据，因此没有将该旧应用视为新 updater 基线，也没有声称完成新基线内的同版本无更新检查。
- 本次是首个 updater 基线 0.1.0 的真实分发，没有发布较新版本，没有进行真实 0.1.0 → 新版下载、安装或重启验收。Intel Mac 与 Windows 目标系统运行验收、Apple 公证及 Windows Authenticode 仍未完成。
