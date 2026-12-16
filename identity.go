package main

// 独立服务器面板的身份信息。它与本地 TangBot 共用算法和本地功能，
// 但数据目录、端口、快捷方式和更新通道完全独立。
const (
	panelAppID       = "TangBotServerPanel"
	panelDisplayName = "TangBot 服务器面板"
	panelDataDirName = "data-serverpanel"
	panelDefaultAddr = "127.0.0.1:8979"
	panelUpdateRepo  = "Arpheis9527/tangbot-serverpanel"
)
