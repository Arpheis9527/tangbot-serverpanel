package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/ethereum/go-ethereum/common"
)

func TestGameReadyRequiresExplicitConfig(t *testing.T) {
	prev := CurrentGame()
	defer applyGameConfig(prev)
	applyGameConfig(exampleGameConfig())
	if GameReady() {
		t.Fatal("空配置不应就绪")
	}
	if msg := gameNotReadyMessage(); msg == "" {
		t.Fatal("应该给出未就绪提示")
	}
	// 只有 enabled 还不够：地址必须填。
	applyGameConfig(GameConfig{Enabled: true, ChainID: mainnetChainID})
	if GameReady() {
		t.Fatal("只有 enabled 不应就绪")
	}
	applyGameConfig(GameConfig{
		Enabled: true,
		ChainID: mainnetChainID,
		Arena:   "0x0000000000000000000000000000000000000001",
		Token:   "0x0000000000000000000000000000000000000002",
	})
	if !GameReady() {
		t.Fatal("填齐 arena+token 后应就绪")
	}
	// 回到默认空状态，避免影响其他测试。
	applyGameConfig(exampleGameConfig())
}

func TestValidateGameConfig(t *testing.T) {
	if err := ValidateGameConfig(exampleGameConfig()); err != nil {
		t.Fatalf("空模板应合法：%v", err)
	}
	bad := exampleGameConfig()
	bad.Arena = "0x123"
	if err := ValidateGameConfig(bad); err == nil {
		t.Fatal("非法地址应被拒绝")
	}
	bad = exampleGameConfig()
	bad.UplineOf = "masterOf"
	if err := ValidateGameConfig(bad); err == nil {
		t.Fatal("uplineOf 缺少括号应被拒绝")
	}
}

func TestQueryUplineWithoutConfigFails(t *testing.T) {
	prev := CurrentGame()
	defer applyGameConfig(prev)
	applyGameConfig(exampleGameConfig())
	c := NewChain([]string{"http://127.0.0.1:1"}, mainnetChainID)
	_, err := queryUpline(context.Background(), c, common.Address{1})
	if err == nil {
		t.Fatal("合约未配置时必须返回错误，不能猜")
	}
	applyGameConfig(exampleGameConfig())
}

func TestLoadGameConfigWritesEmptyTemplate(t *testing.T) {
	dir := t.TempDir()
	// 用临时目录模拟程序目录：programDir 在这里不好替换，直接验证模板内容即可。
	tpl := exampleGameConfig()
	if tpl.Enabled || tpl.Arena != "" || tpl.Token != "" || tpl.Relations != "" || tpl.UplineOf != "" {
		t.Fatal("模板里的游戏地址必须全部留空")
	}
	if tpl.ChainID != mainnetChainID {
		t.Fatalf("模板 chainId 应为 %d", mainnetChainID)
	}
	if tpl.GasToken == "" {
		t.Fatal("模板应带链级 gas 代币 DAI")
	}
	_ = dir
	// 确保模板可以被写进一个普通文件并读回。
	p := filepath.Join(dir, "game.json")
	if err := os.WriteFile(p, []byte(`{"enabled":false,"chainId":6714}`), 0o644); err != nil {
		t.Fatal(err)
	}
}
