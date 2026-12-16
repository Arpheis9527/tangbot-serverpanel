package main

import (
	"os"
	"testing"
)

// TestMain 给整个测试包一个"已配置"的假装游戏环境：测试用的必须是假地址，
// 不能依赖任何真实主网地址。真实运行时默认仍然是全空。
func TestMain(m *testing.M) {
	applyGameConfig(GameConfig{
		Enabled:   true,
		ChainID:   mainnetChainID,
		Arena:     "0x1000000000000000000000000000000000000001",
		Token:     "0x1000000000000000000000000000000000000002",
		Relations: "0x1000000000000000000000000000000000000003",
		UplineOf:  "masterOf(address)",
		GasToken:  defaultGasToken,
	})
	os.Exit(m.Run())
}
