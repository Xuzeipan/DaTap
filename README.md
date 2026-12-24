# DaTap 1.0

轻量级桌面宠物与跨设备加密键鼠共享工具。底层已全面迁移为 **纯 Go + MyGo 原生 UI**（无 WebView、无 Node/Rust 依赖、`CGO_ENABLED=0`），单文件运行，低内存占用。

## 核心特性

- **原生透明宠物窗**：无边框、置顶、透明、不抢焦点；根据姿态图 Alpha 通道自动计算并合并 `InputRegion` 实现精准鼠标穿透，支持拖拽与 5 档缩放（50%–120%）。
- **双模式宠物包兼容**：完全兼容 0.3.x 的 `manifest.json`（3D 俯视桌面视角 `desk` + 经典姿态 `classic`），内置「小黑影猫」与「猪猪侠」，升级后自定义宠物原样保留。
- **3D 键盘背光与低功耗**：按 `manifest.keyboard` 三点仿射投影绘制 5 行实体背光键帽；空闲自动进入休眠，静止时 0 帧循环。
- **原生宠物制作向导**：内置 3×2 AI 精灵图提示词生成、拖放/文件选择导入、纯 Go 绿幕/品红去背与联合包围盒 4:3 自动切图、三点键盘背光标定与未保存退出保护。
- **设备互联 v2（局域网 + 蓝牙）**：
  - `Noise_XX_25519_ChaChaPoly_SHA256` 端到端加密（prologue `datap-link/2` / `datap-ble/2`）与 6 位 Commit-Reveal 安全配对码。
  - mDNS (`_datap._tcp`, `v=2`) + UDP 47321 局域网发现；macOS CoreBluetooth 外设（`purego/objc`）与 Windows BLE 中心端（`tinygo.org/x/bluetooth`）。
  - 可交互拖拽屏幕相对位置，断连或切回本机时自动释放所有远程按键。
- **自动更新与平滑迁移**：基于 `mygo.Updater` 的 Ed25519 双签名更新与增量更新，支持启动失败自动回滚；首次启动自动迁移 0.3.x 窗口状态并保留 `com.datap.app` 数据目录。

## 环境与开发

仅需 **Go 1.27.3+**（打包 Windows NSIS 安装器另需 `makensis`）：

```bash
# 运行全部单元测试与无窗口 UI 视图测试
CGO_ENABLED=0 go test -v ./...

# 本地开发运行
CGO_ENABLED=0 go tool mygo dev

# 重新生成键码映射表（internal/platform/keymap_gen.go）
CGO_ENABLED=0 go run ./tools/keymapgen

# 终端独立验证全局输入监听与 macOS BLE 广播
CGO_ENABLED=0 go run ./cmd/inputprobe -duration 15s -ble
```

## 打包构建

在 macOS 上一条命令同时产出 macOS Universal（arm64 + amd64）与 Windows amd64 安装器：

```bash
GOFLAGS=-buildvcs=false CGO_ENABLED=0 go tool mygo build -platform darwin/universal,windows/amd64
```

产物位于 `build/darwin-universal/` 与 `build/windows-amd64/`。完整发布与 0.3.x 桥接升级流程见 [RELEASING.md](RELEASING.md)。

## 目录结构

```
DaTap/
├── main.go                     # 应用入口：单实例、迁移、窗口、托盘、更新
├── mygo.json                   # MyGo 应用、macOS Info.plist 与 S3 v2 更新配置
├── assets/                     # go:embed 图标与内置宠物（default / ggbond）
├── internal/
│   ├── app/                    # 托盘菜单、设置持久化、0.3.x 迁移与路径
│   ├── pets/                   # manifest 校验、safe_join、扫描/加载/保存
│   ├── input/                  # 宠物输入过滤与 40Hz 鼠标节流
│   ├── platform/               # 纯 Go 键鼠监听/注入/权限（purego / x/sys）
│   ├── ble/                    # BLE GATT 分片流、macOS 外设与 Windows 中心端
│   ├── link/                   # 协议 v2、Noise XX、mDNS 发现、控制与会话管理
│   ├── updates/                # 更新状态机与向导互斥保护
│   └── ui/                     # petview / wizardview / linkview / updateview
├── cmd/inputprobe/             # 平台输入与 BLE 命令行探针
└── tools/
    ├── keymapgen/              # USB HID ↔ macOS ↔ Windows 键码表生成器
    └── bridge/                 # 0.3.x -> 1.0.0 旧 minisign 桥接签名工具
```
