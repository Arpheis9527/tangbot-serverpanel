# TangBot 服务器面板

Anubis 链（chainId 6714）用的独立桌面管理程序。  
它**不是本地 TangBot 的一个标签页**：界面、数据目录、本地端口、快捷方式、更新通道都独立。

当前版本：`v0.1.3`

本程序同时保留了本地 TangBot 的“开始 / 设置”全部功能，并默认打开“服务器”页，用于远程服务器管理：

- 服务器 IP、SSH 密码、本机部署公钥（多台服务器时下拉选择）
- 本地账号组路径、下拉选择/全选/新建空组、从外部路径导入账号组
- 账号解锁口令只在本机内存中校验；验证后锁定，确认可解锁才随部署上传
- 通过 SSH 部署/更新带 systemd 资源限制和健康守护的 TangBot
- DeBox / Telegram 推送配置与测试（DeBox 固定私聊，不发送到群聊）
- 从服务器拉取结果文件，默认保存到系统下载目录
- 机器人创建教程 `bot-guide.html`（程序内按钮可直接打开）
- 本地账号设置新增账号组转移：把选中的队员转到另一个账号组，只移动本机密钥文件
- 接上批量删除本机账号界面：支持选择、确认、密码输入、链上余额检查和跳过原因提示
- 交易广播失败后立即释放待确认记录（对齐 DreamBot v1.0.9），不会永久拦截下一笔交易
- 公共 RPC 批量请求限制对齐：只读批量每批最多 10 个请求，委托状态查询带 nonce 时每批 5 个账号，避免公共节点返回 400

## 下载

- 发布页：<https://github.com/Arpheis9527/tangbot-serverpanel/releases/latest>
- `TangBotServerPanel.exe`（Windows 桌面）
- `TangBotServerPanel-mac-amd64` / `TangBotServerPanel-mac-arm64`（macOS Intel / Apple 芯片）
- `tangbot-serverpanel-linux-amd64`（Linux 桌面/服务器终端）
- `TangBotServerPanel-v0.1.3-windows.zip`（Windows 便携包，内含 `TangBotServerPanel.exe` 与同目录 `bot-guide.html`）
- `bot-guide.html`（单文件教程）

本面板目前提供桌面版（Windows / macOS / Linux）。本地 TangBot 的安卓 APK 仍是独立的本地版，不包含服务器面板；如需独立安卓面板，可另外再做。

> 本地 TangBot 的只读安全监控 `TangBotMonitor` 是独立进程（见主仓库 `monitor/`），不由本面板的一键部署安装；需要单独配置和运行。

## 与本地 TangBot 的隔离

| 项目 | 本地 TangBot | 本服务器面板 |
|---|---|---|
| 程序文件 | `TangBot.exe` 等 | `TangBotServerPanel.exe` 等 |
| 程序旁账号目录 | `data/` | `data-serverpanel/` |
| 用户配置兜底目录 | Windows `%APPDATA%\TangBot`；macOS `~/Library/Application Support/TangBot`；Linux `~/.config/TangBot` | Windows `%APPDATA%\TangBotServerPanel`；macOS `~/Library/Application Support/TangBotServerPanel`；Linux `~/.config/TangBotServerPanel` |
| 本地监听端口 | `127.0.0.1:8977` | `127.0.0.1:8979`（可用 `-addr` 覆盖） |
| 部署配置 / 本机 SSH 密钥 | 不含此功能 | `%APPDATA%\TangBotServerPanel\panel\`（或 `TANGBOT_SERVERPANEL_HOME` 指定的目录） |
| Windows 桌面快捷方式 | `TangBot.lnk` | `TangBot 服务器面板.lnk` |
| 自动更新通道 | `Arpheis9527/tangbot` | `Arpheis9527/tangbot-serverpanel` |

- 两个程序不使用同一个本地账号库。服务器面板需要已有账号时，可以在“本地账户组路径”里指向本地 TangBot 的账号组目录后读取，或使用“导入所选账号组”。
- 服务器面板不会自动导入、覆盖本地 TangBot 的 `data/`，也不会修改本地 bot 的配置。
- 首次运行会在本面板自己的数据目录生成空模板；部署公钥也是本面板专用的新密钥（不复用旧 `TangBotDeploy` 的密钥）。
- 本地功能与服务器面板功能由本程序统一提供；关闭本程序不会影响本地 TangBot 的独立运行，反之亦然。

## 服务器面板行为

- 账号组上传：主账号组映射到服务器 `main`，其余选中组保留组名。
- 部署时只运行选中的账号组；未选中的既有服务器账号组会移到 `/opt/tangbot/disabled-groups/<时间>/` 停用，不会直接删除。
- 被覆盖的选中账号组会先复制到 `/opt/tangbot/backups/<时间>/`。
- 账号解锁口令保存在服务器的 `/opt/tangbot/secrets/unlock.secret`，与账号组目录分开；本机不保存该口令。
- 部署前会确认，部署中途失败会尽量重新拉起原服务。
- 服务器需要 Linux + systemd，SSH 用户要能执行 `systemctl`、写 `/opt` 和 `/etc/systemd/system`（通常为 root）。
- 当前 SSH 连接不校验证书/主机密钥指纹，只建议在可信网络使用。
- “更新程序”只更新服务器二进制，不更新 systemd unit 和账号组；完整更新请重新部署。
- 服务器二进制从 `Arpheis9527/tangbot` 的 Release 下载。服务器端程序仍是 TangBot；本面板负责管理与部署。

## 用法

Windows 直接运行 `TangBotServerPanel.exe`；macOS 运行对应架构的可执行文件；Linux 运行 `tangbot-serverpanel-linux-amd64`。默认使用 WebView 打开桌面窗口，失败时会回退到系统浏览器。命令行参数沿用本地版：

```powershell
.\TangBotServerPanel.exe -no-open -addr 127.0.0.1:8979
.\TangBotServerPanel.exe -browser        # 用系统浏览器打开
.\TangBotServerPanel.exe -server         # 服务器模式
```

需要特别指定数据目录时，可用环境变量 `TANGBOT_SERVERPANEL_HOME`（部署配置与本机部署密钥）以及启动参数 `-keys`（本地账号库路径）。

## 构建

```powershell
# Windows / macOS Intel / macOS ARM / Linux
powershell -ExecutionPolicy Bypass -File .\tools\build_all_targets.ps1 -Go 'go'
```

或：

```powershell
go build -trimpath -ldflags "-s -w -H=windowsgui" -o TangBotServerPanel.exe .
GOOS=darwin GOARCH=amd64 go build -trimpath -ldflags "-s -w" -o TangBotServerPanel-mac-amd64 .
GOOS=darwin GOARCH=arm64 go build -trimpath -ldflags "-s -w" -o TangBotServerPanel-mac-arm64 .
GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "-s -w" -o tangbot-serverpanel-linux-amd64 .
```

更新清单位于 `update/pc-version.json` 和 `update/mac-version.json`，由本仓库的 Release 提供。

## 许可与致谢

- MIT，见 [LICENSE](LICENSE)。
- 本地多号开打/账号框架基于 FunBot 与 DreamBot 的功能合并改造；原版权声明保留。
- 界面视觉素材来自 funtang.gg，仅作界面演示，**不在 MIT 许可覆盖范围内**。
- 仅供技术研究与自用。多号参与、代打可能违反游戏规则，风险自担。

更详细的部署步骤见 [docs/教程-服务器.md](docs/教程-服务器.md)。
