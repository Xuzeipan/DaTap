# Changelog

## 1.0.0-beta.2

- 修复宠物窗、宠物制作向导、设备互联布局和更新进度条在状态变化时不刷新（改用 `ui.Effect` + `Repaint`）。
- 设备互联的身份密钥改为存在应用数据目录的 `.identity-v2.key`（0600），不再依赖系统钥匙串，避免 ad-hoc 签名重装后反复弹钥匙串授权。

## 1.0.0-beta.1

DaTap 1.0 的 MyGo 重构测试版（纯 Go + MyGo 原生 UI，不再依赖 WebView / Node / Rust）。

- 重写为纯 Go：`main.go` + `internal/`（pets、input、platform、link、ble、ui、updates、app），`CGO_ENABLED=0`。
- 原生透明宠物窗、托盘菜单、宠物包兼容、输入监听、键鼠共享 v2（局域网 + 蓝牙）、宠物制作向导、更新器。
- 新增 `mygo.json` 更新源（`datap-updates` 桶 `v2/` 前缀）、`tools/bridge`（0.3.x → 1.0.0 桥接包）、`tools/keymapgen`。

## 1.0.0

DaTap 1.0 正式版（MyGo 重构）。待测试版验收后发布。
