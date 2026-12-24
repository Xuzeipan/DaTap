# DaTap 1.0 发布与桥接升级指南

## 1. 工具链准备

- **Go 1.27.3+**（`CGO_ENABLED=0`，无需 Node/Rust/Xcode C 编译器）
- **NSIS (`makensis`)**：macOS 下 `brew install nsis`，用于在 macOS 上交叉生成 Windows 安装器

## 2. 密钥管理

所有私钥保存在 `.private/`（已加入 `.gitignore`，严禁提交）：

- `.private/mygo-update.key`（权限 `600`）与 `.private/mygo-update.pub`：MyGo Ed25519 更新密钥（由 `go tool mygo keygen -o .private` 生成，公钥已写入 `mygo.json` 的 `updates.publicKey`）。
- `.private/updater.key`：0.3.x 遗留的 Tauri minisign 私钥，**桥接期（至少 3 个月）内必须保留**。

## 3. 常规发布（v2 更新源，1.0.0+）

`mygo.json` 已配置 S3（rains3 `datap-updates` 桶 `v2/` 前缀）：

```bash
# 1. 运行全部测试
CGO_ENABLED=0 go test -count=1 ./...

# 2. 构建 macOS Universal 与 Windows amd64，并签名上传至 S3 v2/
MYGO_UPDATER_PRIVATE_KEY="$(cat .private/mygo-update.key)" \
AWS_ACCESS_KEY_ID="<key>" \
AWS_SECRET_ACCESS_KEY="<secret>" \
GOFLAGS=-buildvcs=false CGO_ENABLED=0 \
go tool mygo build -platform darwin/universal,windows/amd64 -upload
```

本地仅构建不上传：

```bash
GOFLAGS=-buildvcs=false CGO_ENABLED=0 \
go tool mygo build -platform darwin/universal,windows/amd64
```

## 4. 0.3.x → 1.0.0 桥接发布

已安装 0.3.x（Tauri 2）的老用户会检查 S3 `stable/latest.json` 并校验 minisign 签名（含 `version:1.0.0` trusted comment）。使用 `tools/bridge` 生成桥接包：

```bash
CGO_ENABLED=0 go run ./tools/bridge \
  -version 1.0.0 \
  -key .private/updater.key \
  -mac-app build/darwin-universal/DaTap.app \
  -win-setup build/windows-amd64/datap-setup-1.0.0-amd64.exe \
  -out build/bridge
```

产出：
- `build/bridge/DaTap.app.tar.gz` + `.sig`（macOS universal，同时供 `darwin-aarch64` 与 `darwin-x86_64` 使用）
- `build/bridge/DaTap-setup.exe` + `.sig`
- `build/bridge/latest.json`

发布前需在干净环境演练完整链路：`0.3.0 → 1.0.0（桥接）→ 1.0.1（v2 源）`，覆盖 macOS arm64、macOS x64 与 Windows x64。

## 5. 代码签名说明

当前 macOS 使用 ad-hoc 签名（`-`），Windows 未配置 Authenticode：首次分发可能触发 Gatekeeper / SmartScreen 提示，macOS 更新后如需重新授予输入监控/蓝牙权限，应用会自动在界面给出授权指引。
