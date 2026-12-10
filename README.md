# DaTap

跟着你敲键盘、动鼠标的影子桌面宠物。

DaTap 使用 Tauri 2 构建，在透明置顶的小窗口里放一只陪你工作的宠物：打字时敲键盘，移动鼠标时跟着操作，空闲时安静睡觉。支持切换内置角色，也可以制作自己的宠物。

> 当前版本：`0.1.0`。面向 macOS 和 Windows，仓库已配置两个平台的打包流程；实际兼容性以对应平台的构建和运行结果为准。

## 功能

- **跟随键鼠**：根据全局键盘、鼠标移动和点击事件切换姿态，空闲后进入休眠状态。
- **桌面陪伴**：透明、无边框、置顶窗口，支持拖动位置；透明区域允许鼠标穿透。
- **内置角色**：小黑影猫、猪猪侠，支持通过托盘菜单切换。
- **自定义宠物**：支持桌面视角和经典姿态两种宠物包格式。
- **宠物制作向导**：生成图片提示词，导入 3×2 精灵图，自动切图、去除纯绿或品红背景，保存后切换为新宠物。
- **托盘控制**：显示或隐藏、暂停跟随、调整大小、打开宠物文件夹、刷新宠物列表、设置开机自启。
- **窗口记忆**：保存窗口位置和尺寸。
- **软件更新**：启动后台检查，托盘打开关于更新窗口；手动下载、验签、安装并重启，保护未保存向导。

## 本地开发

### 环境准备

- Node.js：建议使用 `22` 或更新版本。
- pnpm：建议使用 `10`。
- Rust：稳定版工具链，通过 [rustup](https://rustup.rs/) 安装。
- 系统构建依赖：参考 [Tauri 环境准备文档](https://v2.tauri.app/start/prerequisites/)。macOS 需要 Xcode Command Line Tools；Windows 需要 Microsoft C++ Build Tools 和 WebView2。

### 安装与启动

在项目根目录执行：

```bash
pnpm install --frozen-lockfile
pnpm tauri dev
```

Tauri 会自动启动 Vite 开发服务，并打开桌面宠物窗口。应用功能主要通过系统托盘操作；macOS 上入口位于菜单栏。

### 常用命令

| 命令 | 用途 |
| --- | --- |
| `pnpm dev` | 仅启动 Vite 前端开发服务，默认端口为 `1420` |
| `pnpm tauri dev` | 启动完整桌面应用 |
| `pnpm build` | 执行 TypeScript 类型检查并构建前端 |
| `pnpm preview` | 预览前端构建产物 |
| `pnpm tauri build` | 构建桌面应用和安装包 |

全局键鼠监听、托盘、窗口控制和宠物包保存依赖 Tauri 桌面环境，单独在浏览器中打开前端无法体验全部功能。

桌面打包产物默认位于 `src-tauri/target/release/bundle/`；指定编译目标时，位于 `src-tauri/target/<target>/release/bundle/`。

## 使用说明

启动后，通过托盘菜单可以：

| 菜单 | 作用 |
| --- | --- |
| 显示 / 隐藏 | 切换宠物窗口可见性 |
| 跟随键鼠 | 开启或暂停输入响应 |
| 宠物大小 | 选择 50%、65%、80%、100% 或 120% |
| 切换宠物 | 选择内置角色或自定义宠物 |
| 创建宠物向导… | 打开宠物制作工具 |
| 刷新宠物列表 | 重新扫描手动添加的宠物包 |
| 打开宠物文件夹 | 打开应用数据目录下的 `pets/` 文件夹 |
| 开机自启 | 开启或关闭登录后自动启动 |
| 关于 DaTap / 检查更新… | 查看版本、更新说明、进度，下载安装并重启 |
| 退出 | 关闭应用 |

### macOS 输入监控权限

跟随键鼠需要系统的「输入监控」权限。

1. 点击托盘菜单中的「输入监控授权指引…」。
2. 在「系统设置 → 隐私与安全性 → 输入监控」中，允许 DaTap 或系统提示的实际运行程序。
3. 完全退出应用，再重新启动。

如果宠物能显示但不响应键鼠，先检查此权限，再确认托盘中的「跟随键鼠」已开启。

## 制作自己的宠物

### 通过向导制作

1. 从托盘打开「创建宠物向导…」。
2. 填写宠物 ID、显示名称和角色描述，选择画风及抠图底色。
3. 复制提示词，在你使用的图片生成工具中生成 **3 列 × 2 行** 的精灵图，建议宽高比为 `16:9`。
4. 将图片拖入向导，调整抠图强度、边缘柔化和去溢色，检查六个姿态的预览。
5. 点击「保存并切换为当前宠物」。

向导支持导入 PNG、JPG 和 WebP。切图和抠图在本地处理；图片生成需要自行在外部工具中完成。

六个格子的顺序为：

| 行 | 第 1 列 | 第 2 列 | 第 3 列 |
| --- | --- | --- | --- |
| 第 1 行 | 待机 | 敲左键区 | 敲右键区 |
| 第 2 行 | 鼠标左摆 | 鼠标右摆 | 睡觉 |

各格应保持角色位置、镜头、尺寸和桌面布局一致，只改变动作与表情，以减少姿态切换时的跳动。底色尽量避开角色本身的颜色。

### 手动添加宠物包

通过托盘「打开宠物文件夹」，为每个宠物建立独立目录：

```text
pets/
└── my-pet/
    ├── manifest.json
    ├── desk_idle.png
    ├── desk_tap_left.png
    ├── desk_tap_right.png
    ├── desk_mouse_left.png
    ├── desk_mouse_right.png
    └── desk_sleep.png
```

桌面视角宠物包的 `manifest.json` 示例：

```json
{
  "name": "我的桌面宠物",
  "mode": "desk",
  "desk": {
    "body": "desk_idle.png",
    "tapLeft": "desk_tap_left.png",
    "tapRight": "desk_tap_right.png",
    "mouseLeft": "desk_mouse_left.png",
    "mouseRight": "desk_mouse_right.png",
    "sleep": "desk_sleep.png"
  },
  "keyHoldMs": 110,
  "idleToSleepSec": 60
}
```

- `keyHoldMs`：敲键姿态的保持时间，单位为毫秒。
- `idleToSleepSec`：空闲多久后进入睡眠，单位为秒。
- 宠物包图片支持 PNG 和 WebP，建议使用透明背景，尺寸与对齐方式保持一致。
- 单张图片上限为 4 MB，加载的图片合计上限为 24 MB。
- 文件名应直接引用当前宠物目录中的文件，不使用路径。宠物 ID 不要以 `.` 或 `__` 开头，建议使用 `my-pet` 这样的英文、数字和连字符组合。

添加后，在托盘中选择「刷新宠物列表」，再通过「切换宠物」选择新角色。完整桌面视角示例见 [`public/pets/default/`](public/pets/default/)。

## 技术与目录

前端使用 TypeScript、原生 DOM 和 Vite；桌面端使用 Tauri 2、Rust 与系统 WebView。全局输入由 `openloaf-rdev` 监听，通过 Tauri 事件传递给前端，驱动宠物姿态切换。

```text
DaTap/
├── index.html                 # 宠物窗口
├── wizard.html                # 宠物制作向导
├── src/
│   ├── main.ts                # 宠物渲染、姿态切换与鼠标穿透
│   ├── style.css              # 宠物窗口样式
│   ├── wizard.ts              # 提示词、切图、抠图与保存
│   └── wizard.css             # 向导样式
├── public/pets/               # 内置宠物资源
├── src-tauri/
│   ├── src/lib.rs             # 输入监听、托盘、窗口与宠物包管理
│   ├── capabilities/          # 桌面窗口权限配置
│   ├── icons/                 # 应用与托盘图标
│   ├── Cargo.toml             # Rust 依赖
│   └── tauri.conf.json        # 应用与打包配置
├── scripts/                   # 本地构建、验签、雨云 S3 发布与测试
├── updates.html               # 关于与更新窗口
├── RELEASING.md                # 密钥备份、跨平台构建与发布操作
└── vite.config.ts             # 宠物、向导、更新窗口多页面构建
```

原始设计参考见 [桌面宠物（Tauri 2）完整方案](<桌面宠物（Tauri 2）完整方案.md>)。该文档包含早期设计和示例代码，实际行为以当前源码为准。

## 发布

采用 Mac 本地构建与雨云 S3 发布，原 release Actions 已移除。macOS 提供 ARM / Intel 的 app.tar.gz 和 DMG，Windows 通过 cargo-xwin 构建 x64 NSIS。三平台完整且验签通过后才允许发布 stable/latest.json。

```bash
node scripts/build-release.mjs darwin-aarch64 --preflight
node scripts/build-release.mjs windows-x86_64 --preflight
node --test scripts/release.test.mjs
```

完整构建、发布 dry-run、凭证注入及 **updater 私钥备份** 步骤见 [RELEASING.md](RELEASING.md)。本地私钥在被忽略的 `.private/updater.key`，请离线加密备份，切勿提交。updater 独立签名不等同于 Apple 代码签名或公证；本项目当前没有 Apple 开发证书。实际验证和未完成项见 [TEST_RESULTS.md](TEST_RESULTS.md)。
