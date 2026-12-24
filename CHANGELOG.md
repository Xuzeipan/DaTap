# Changelog

## 1.0.1

- 修复设备互联：在双方确认配对之前，请求、接受、释放、帧、布局、设置类控制消息会被忽略，未确认配对时收到 Ready 也不会进入已连接状态（新增配对状态校验 `paired`）。

## 1.0.0-beta.2

- 修复宠物窗、宠物制作向导、设备互联布局和更新进度条在状态变化时不刷新（改用 `ui.Effect` + `Repaint`）。
- 设备互联的身份密钥改为存在应用数据目录的 `.identity-v2.key`（0600），不再依赖系统钥匙串，避免 ad-hoc 签名重装后反复弹钥匙串授权。

## 1.0.0-beta.1

DaTap 1.0 的 MyGo 重构测试版（纯 Go + MyGo 原生 UI，不再依赖 WebView / Node / Rust）。

- 重写为纯 Go：`main.go` + `internal/`（pets、input、platform、link、ble、ui、updates、app），`CGO_ENABLED=0`。
- 原生透明宠物窗、托盘菜单、宠物包兼容、输入监听、键鼠共享 v2（局域网 + 蓝牙）、宠物制作向导、更新器。
- 新增 `mygo.json` 更新源（`datap-updates` 桶 `v2/` 前缀）、`tools/bridge`（0.3.x → 1.0.0 桥接包）、`tools/keymapgen`。

## 1.0.0

DaTap 1.0 正式版：底层从 Tauri 2（Rust + WebView）整体重写为 **纯 Go + MyGo 原生 UI**，单文件运行，无 WebView、无 Node/Rust 依赖，内存占用更低。

- 原生透明宠物窗：无边框、置顶、透明、不抢焦点，按姿态图 Alpha 自动计算鼠标穿透；支持拖拽与 5 档缩放（50%–120%）。
- 双模式宠物包兼容 0.3.x 的 `manifest.json`（`desk` 3D 俯视视角 + `classic` 经典姿态），内置「小黑影猫」与「猪猪侠」，升级后自定义宠物原样保留。
- 3D 键盘背光与低功耗：按 `manifest.keyboard` 三点仿射投影绘制 5 行实体背光键帽；空闲自动休眠，静止时 0 帧循环。
- 原生宠物制作向导：3×2 AI 精灵图提示词、拖放/文件选择导入、纯 Go 绿幕/品红去背与 4:3 自动切图、三点键盘背光标定。
- 设备互联 v2（局域网 + 蓝牙）：`Noise_XX_25519_ChaChaPoly_SHA256` 端到端加密、6 位 Commit-Reveal 配对码、mDNS + UDP 47321 发现、macOS CoreBluetooth 外设与 Windows BLE 中心端；失联/切回本机自动释放远程按键。
- 自动更新改用 mygo.Updater：Ed25519 双签名 + 增量（delta）更新，启动失败自动回滚；首次启动自动迁移 0.3.x 的窗口状态与偏好设置。
- 0.3.x 老用户通过桥接包平滑升级到 1.0.0（保留原 `com.datap.app` 数据目录）。
- 修复：宠物窗、宠物制作向导、设备互联布局和更新进度条在状态变化时不刷新；设备互联身份密钥改存应用数据目录 `.identity-v2.key`（0600），不再反复弹钥匙串授权。
