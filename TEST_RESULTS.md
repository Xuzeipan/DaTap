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

<a id="link-p0"></a>
## 2026-12-12 · 设备互联 P0 / P1

在初始 P0 / P1 检查点，版本仍为 0.1.0，仅启用了宠物被动监听。以下为独立自检的历史记录。0.2.0 的验证结果见下节。

- macOS 27.0.1 arm64 上，自检进程在沙箱外通过输入监控和发送事件权限检查。应用打包后仍需独立检查权限。
- Mac 的 `--motion` 实测通过。HID 层丢弃带测试标记的移动后，会话层没有收到它，但光标坐标仍然变化。自检显式复位后，再放行一次 16 像素的移动，核对会话层收到事件、目标位置正确、最终回到起点（误差不超过 1）。后续控制端还需验证持续移动、边缘和隐藏光标恢复。
- Windows x64 通过 `cargo xwin check --locked --target x86_64-pc-windows-msvc --all-targets`，尚未在 Windows 真机运行。
- `cargo test --locked --all-targets` 通过 5 项。覆盖宠物停用时的键鼠及双轴滚动分发、重复按键与过期恢复、Windows 快捷键状态，以及原有更新测试。前端构建和 11 项发布脚本测试通过。

### 本机复测

在单显示器桌面运行，松开按键和鼠标按钮，光标放在屏幕中央。以下命令从项目根目录执行。

```sh
cd src-tauri
cargo run --locked --example input_probe -- --check
cargo run --locked --example input_probe -- --motion
cargo run --locked --example input_probe -- --run
```

已有可执行文件时可直接传同名参数，例如 PowerShell 中的 `.\input_probe.exe --run`。无参数仅显示帮助。`--check` 不启动钩子。`--motion` 执行移动测试，期间请保持静止。`--run` 还会等待最多 20 秒，按提示在空白处点击、横向和纵向滚动，最后按 Ctrl + Alt + Esc（Mac 上 Alt 为 Option）。自检只拦截带指定标记的模拟移动，物理操作仍会送给前台应用。自检不记录输入内容。

待验收项包括双端物理输入、紧急键冲突、键盘注入与释放、双机双向控制，以及宠物隐藏、暂停跟随与恢复后的动画回归。

<a id="link-020"></a>
## 2026-12-12 · 0.2.0 设备互联测试版

开发环境为 macOS 27.0.1 arm64。保留正在运行的旧版 DaTap，未替换本机应用，未修改系统授权或防火墙。没有可供本次联调的 Windows 真机。双机安装验收仍待完成。

### 验证覆盖

| 项目 | 结果 | 验证范围 |
| --- | --- | --- |
| Rust | 23 项通过 | 22 项库测试和 1 项自检工具测试，含显式启用的回环组播测试 |
| 本机 mDNS | 两个实例均发现对方 | 在回环网卡用测试名注册并解析，实测约 0.88 秒和 0.96 秒。不能代表实际 Wi-Fi 发现速度 |
| 配对与信任 | 回环通过 | 真实 TCP 和 Noise XX，核对六位码、未确认时拒绝输入、拒绝与过期、单次连接不留信任、可信重连、撤销后拒绝、身份不匹配 |
| 控制与恢复 | 模拟输入通过 | 双向发起、同时请求仲裁、权限交集、按住键鼠时拒绝切换、抢回、断线释放、序号与持有状态不一致、队列溢出、心跳与镜像布局 |
| Mac 原生输入 | 专用探针的移动、过滤与复位通过 | 见 P0。完整应用的持续过滤、隐藏光标和物理快捷键仍需在安装后复测 |
| 互联窗口 | 前端构建通过 | Playwright 使用本机 Chrome 与模拟 Tauri 响应检查关闭、发现、配对、已连接、控制设置、已信任设备和位置切换。760 × 620 及设置页 660 × 540 无额外滚动 |
| 静态检查 | 项目代码通过 | Clippy 开启警告即失败。现有间接依赖 `block 0.1.6` 仍有后续 Rust 兼容性提示 |
| 发布脚本 | 11 项通过 | 覆盖签名、架构、版本与发布保护逻辑。未上传任何 0.2.0 对象 |

### 可重复执行的检查

从仓库根目录执行。回环测试需要允许绑定本机端口，测试不向桌面发送真实按键和点击。

```sh
pnpm build
pnpm test:release
cd src-tauri
cargo clippy --locked --all-targets -- -D warnings
cargo test --locked --all-targets -- --include-ignored --nocapture
```

### 双机验收记录表

先按 [README](README.md#设备互联020-测试版) 完成安装后的授权。使用无敏感内容的空白文档，分别以 Mac 和 Windows 作为控制端。每次异常后核对两端托盘、光标可见性、本地打字及鼠标按钮状态。

| 顺序 | 操作 | 通过条件 | 实测 |
| --- | --- | --- | --- |
| 1 | 记录两端系统版本、显示器分辨率、缩放和网络类型，开启共享 | 互相可见，手动 IP 也可连接 | 待测 |
| 2 | 分别执行拒绝、等待 60 秒、只确认一端、仅授权本次 | 不能提前控制，本次授权结束后无新增信任 | 待测 |
| 3 | 双方信任后重启、切换 IP、断开、移除信任 | 可信重连恢复布局且控制权在本机，断开后不自行重连，移除后要求配对 | 待测 |
| 4 | 双方验证两个快捷键，尝试单向权限和同时切换 | 权限取交集，任何时刻最多一方接管 | 待测 |
| 5 | 四向进入与返回，Retina 和 Windows 125% / 150% | 光标按比例对应，拖动时不误跨屏 | 待测 |
| 6 | 双击、右键、中键、拖动、触控板双轴滚动、长按、中英文、复制粘贴、切换应用 | 只作用于目标应用，无重复或卡键 | 待测 |
| 7 | 按住修饰键和鼠标时断网、退出、强退、锁屏、休眠、撤销权限 | 恢复本机控制，无残留按键，唤醒后不自动接管 | 待测 |
| 8 | 本地抢回、紧急退出、关闭共享、暂停跟随、隐藏宠物 | 可随时退出，关闭共享后无监听或广播；宠物设置独立 | 待测 |
| 9 | 复测制作、切换宠物、窗口记忆、更新流程并连续运行 1 小时 | 无明显卡顿、卡键、丢失光标或回归 | 待测 |

记录发现、重连、跨屏、断线恢复各阶段耗时。输入端到端延迟需要独立测量，窗口显示的网络往返时间不能替代它。协议组合尚未经过独立安全审计。

### 安装包与本地发布预演

在 `releases/0.2.0/` 生成 Apple Silicon 和 Intel 的 DMG、各自的 updater 归档，以及 Windows x64 NSIS 安装程序。Finder 的磁盘映像排版脚本超时后，改用 `CI=true` 构建。使用 `node scripts/publish-release.mjs --dry-run release-notes.md` 复核 8 个分发文件，更新签名、版本、架构与 DMG 内应用一致性均通过。未发布。Mac 未做 Developer ID 公证，Windows 未做 Authenticode 签名。

| 安装包 | SHA-256 |
| --- | --- |
| Apple Silicon | `1ecd5c6f4d4a67f19173848f4833c97da0ec6af972d18901bcec4cc0530f2f56` |
| Intel Mac | `afdcb7cdad4dadbd925596629315c89159761b55b878bca1783a45d4d2a4b6f0` |
| Windows x64 | `7dc8a1573d1453e70bc4bc1de80e524c5ca72e73b2dd6e4bd70eb4fe9b671db0` |

## 2026-12-13 · 设备互联握手取消与超时

基于 `main` 的 `b7bb382`。两处缺陷共用一个连接生命周期，修复范围限于 `src-tauri/src/link/manager.rs` 和回归测试。

- **LINK-001** 由连接尝试负责关闭已登记的 socket。只有成功构造会话后才解除关闭保护。握手失败、超时或取消时，对底层连接执行双向关闭，唤醒阻塞中的工作线程。
- **LINK-002** 用同一把锁保护取消状态和 socket 登记。取消先发生时，登记失败且不进入握手。登记先发生时，取消方能找到并关闭 socket。锁不跨越网络握手。
- **验收方式** 使用本机 TCP 回环连接，分别控制登记前、登记后和超时三个时序。检查对端能观察到关闭、旧线程退出且不能产生新会话。随后验证新连接能正常完成握手并继续通信。

**结果**　macOS 本机执行 `cargo test --offline --locked --manifest-path src-tauri/Cargo.toml --all-targets -- --include-ignored`，27 项全部通过。新增 4 项回归测试覆盖登记前后取消、连续 8 次超时、取消后重新连接与加密消息收发。超时测试回拨连接起始时间，使用真实 TCP 连接，检查对端读到 EOF 且工作线程释放最后一个共享引用。`cargo clippy --offline --locked --manifest-path src-tauri/Cargo.toml --all-targets -- -D warnings` 退出码为 0，有 1 条 warning。修改文件 `manager.rs` 单独运行 rustfmt 检查通过；crate 级 `cargo fmt --check` 仍会报告 `lib.rs` 中与本次修复无关的既有格式差异。尚未双机实测。

### 2026-12-14 · dev 分支设备发现和手动连接回归

macOS 上用非阻塞连接和延迟首包复现了接收端错误 35、发起端提前读到 EOF。恢复阻塞握手后，本机独立实验连续 5 次完成加密通信，首包延迟 50 毫秒，后续消息延迟 250 毫秒。

- Rust 全目标测试包含回环 mDNS，库测试 29 项、示例测试 1 项全部通过。Clippy 严格检查及 Windows x64 的 cargo xwin check 通过。
- 本机临时程序直接使用项目的发现模块。占用 UDP 47321 时 mDNS 仍能启动，连续 3 轮释放和重新绑定成功。使用模拟的同网段接口信息向本机投递两条相同的 UDP 公告，轮询后仅保留一条记录。
- 待双机复测。Mac 和 Windows 都安装含此改动的版本，分别测试单端刷新、双方轮流发起手动连接、仅 UDP 可用时发现设备、关闭共享后设备消失。观察至少 20 秒，确认重复公告不产生重复设备。尚未确认原网络中 mDNS 公告缺失的具体原因。

### 2026-12-14 · 心跳中断时恢复本机控制

- `pnpm build`、`pnpm test:release` 通过（11 项）；`cargo test --offline --locked --manifest-path src-tauri/Cargo.toml --all-targets -- --include-ignored` 通过（32 个库测试和 1 个示例测试）。覆盖迟到及过期 Pong、远程输入释放、心跳恢复后不重新验证即可切换，以及配对窗口只在新配对时显示。
- `cargo clippy --offline --locked --manifest-path src-tauri/Cargo.toml --all-targets -- -D warnings` 退出码为 0；构建报告第三方依赖 `block 0.1.6` 的未来兼容性 warning。改动的 Rust 文件 rustfmt 检查通过。
- 本机回归通过；尚未在两台真实设备上验证网络中断、恢复和控制切换。

<a id="ble-030"></a>
## 0.3.0 本地蓝牙开发验证

在 macOS 上构建。首次沙箱测试无法绑定回环端口，允许本机网络后重新执行。连续滚动合并后，队列上限测试改用交替按下和释放，并单独验证移动和滚动合并顺序。

- `pnpm build` 通过，`pnpm test:release` 11 项通过。
- 在 src-tauri 执行 `cargo test --locked --all-targets -- --include-ignored --nocapture`，38 项库测试及 1 项示例测试通过，无忽略。包含真实本机 TCP 与 mDNS 回环、模拟 BLE 双向分片、超长、乱序、超时、背压、序号回绕、旧配置迁移、LAN 信任转 BLE、重新验证与双向切换。
- `cargo clippy --locked --all-targets -- -D warnings` 和 `cargo xwin check --locked --all-targets --target x86_64-pc-windows-msvc` 通过。
- Tauri release 构建 macOS universal 和 Windows x64 NSIS，关闭本地打包的 updater 产物。macOS 使用 ad hoc 签名，未公证。lipo 确认 arm64 和 x86_64，codesign 严格校验通过，Info.plist 有两个蓝牙权限用途项，hdiutil verify 通过。Windows 为交叉编译，未签名，7zz t 通过。构建警告包括 block 0.1.6 未来兼容性及 MSVC CRT 调试符号缺失。安装包与 SHA256SUMS 位于 `releases/0.3.0-local/`，未上传。
- 统计脚本以三条合成数据验证，未采集真实输入。

### 内存回环模拟

执行 `cargo test --lib paced_simulation -- --nocapture` 可复现。一次调试构建运行结果如下。每档约 1 秒，合成移动帧经 Noise、分片、内存队列再原路回送，两个方向 ATT 载荷上限模拟为 20 和 71 字节。未经过蓝牙栈、射频、系统输入钩子、注入或显示。

| 源频率 Hz | 回送数 | RTT P50 μs | RTT P95 μs |
|---:|---:|---:|---:|
| 60 | 60 | 658 | 968 |
| 90 | 90 | 669 | 767 |
| 125 | 125 | 693 | 1657 |
| 250 | 250 | 665 | 1736 |

真实 Mac 与 Windows BLE 发现、订阅、关 Wi-Fi 双向操控、实际输入延迟及抖动、拥塞共存、睡眠恢复、两小时长稳、权限提示、桌宠和旧版双机回归均待验收。没有 RFCOMM 实测对照。参见[双机测试表](BLE_TEST.md)。
