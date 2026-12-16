package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
)

// GameConfig 是凌烟阁链上地址配置。
//
// 合约公布前所有游戏地址留空。程序不猜、不默认、不绑定任何地址或合约：
// 没填齐就拒绝一切写链操作，只会提示用户。
type GameConfig struct {
	Enabled   bool   `json:"enabled"`
	ChainID   int64  `json:"chainId"`
	Arena     string `json:"arena"`
	Token     string `json:"token"`
	Relations string `json:"relations"`
	UplineOf  string `json:"uplineOf"`
	GasToken  string `json:"gasToken"`
}

// GameStatus 下发给界面，只包含是否就绪与已填的地址，不包含密钥。
type GameStatus struct {
	Ready      bool   `json:"ready"`
	Enabled    bool   `json:"enabled"`
	ChainID    int64  `json:"chainId"`
	Arena      string `json:"arena"`
	Token      string `json:"token"`
	Relations  string `json:"relations"`
	UplineOf   string `json:"uplineOf"`
	GasToken   string `json:"gasToken"`
	ConfigPath string `json:"configPath"`
	Message    string `json:"message"`
}

var (
	gameCfgMu sync.RWMutex
	gameCfg   = GameConfig{ChainID: mainnetChainID}
)

// defaultGasToken 是 Anubis 链的 gas 代币 DAI（链级常量，不属于游戏合约）。
const defaultGasToken = "0x83fd06F0846d9D90B3016bF670Efe2E0B11cDe14"

func gameConfigPath() string { return filepath.Join(programDir(), "game.json") }

// GameConfigPath 返回当前数据目录下的 game.json 路径（界面/文档展示用）。
func GameConfigPath() string { return gameConfigPath() }

// CurrentGame 返回当前内存里的游戏配置。
func CurrentGame() GameConfig {
	gameCfgMu.RLock()
	defer gameCfgMu.RUnlock()
	return gameCfg
}

func validAddr(s string) (common.Address, bool) {
	s = strings.TrimSpace(s)
	if s == "" || !common.IsHexAddress(s) {
		return common.Address{}, false
	}
	a := common.HexToAddress(s)
	if a == (common.Address{}) {
		return common.Address{}, false
	}
	return a, true
}

// GameReady 只有 enabled=true 且 arena、token 都填了合法非零地址才为真。
func GameReady() bool {
	g := CurrentGame()
	if g.ChainID != 0 && g.ChainID != mainnetChainID {
		return false
	}
	_, okArena := validAddr(g.Arena)
	_, okToken := validAddr(g.Token)
	return g.Enabled && okArena && okToken
}

func gameNotReadyMessage() string {
	g := CurrentGame()
	var missing []string
	if !g.Enabled {
		missing = append(missing, "enabled=true")
	}
	if _, ok := validAddr(g.Arena); !ok {
		missing = append(missing, "arena")
	}
	if _, ok := validAddr(g.Token); !ok {
		missing = append(missing, "token")
	}
	if g.ChainID != 0 && g.ChainID != mainnetChainID {
		missing = append(missing, fmt.Sprintf("chainId=%d（必须是 %d）", mainnetChainID, mainnetChainID))
	}
	return "游戏合约待公布：请在 " + gameConfigPath() + " 填入 " + strings.Join(missing, " / ") + " 后再操作。程序不会使用任何默认地址。"
}

// ValidateGameConfig 检查一份配置是否可接受（空配置也合法，只是未就绪）。
func ValidateGameConfig(g GameConfig) error {
	if g.ChainID != 0 && g.ChainID != mainnetChainID {
		return fmt.Errorf("chainId 必须是 %d（Anubis）", mainnetChainID)
	}
	for name, v := range map[string]string{"arena": g.Arena, "token": g.Token, "relations": g.Relations, "gasToken": g.GasToken} {
		if strings.TrimSpace(v) == "" {
			continue
		}
		if _, ok := validAddr(v); !ok {
			return fmt.Errorf("%s 不是合法地址：%q", name, v)
		}
	}
	// relationships 为空时用 arena；uplineOf 为空表示查询函数还没公布。
	if g.UplineOf != "" {
		if !strings.Contains(g.UplineOf, "(") || !strings.HasSuffix(g.UplineOf, ")") {
			return fmt.Errorf("uplineOf 格式应为 函数名(address)，例如 masterOf(address)")
		}
	}
	return nil
}

func exampleGameConfig() GameConfig {
	return GameConfig{
		Enabled:   false,
		ChainID:   mainnetChainID,
		Arena:     "",
		Token:     "",
		Relations: "",
		UplineOf:  "",
		GasToken:  defaultGasToken,
	}
}

// applyGameConfig 把配置写进 Mainnet（程序其余部分只认 Mainnet）。
func applyGameConfig(g GameConfig) {
	gameCfgMu.Lock()
	if g.ChainID == 0 {
		g.ChainID = mainnetChainID
	}
	gameCfg = g
	gameCfgMu.Unlock()

	arena, _ := validAddr(g.Arena)
	token, _ := validAddr(g.Token)
	relations, okRel := validAddr(g.Relations)
	if !okRel {
		relations = arena
	}
	gas, okGas := validAddr(g.GasToken)
	if !okGas {
		gas = common.HexToAddress(defaultGasToken)
	}
	Mainnet.Arena = arena
	Mainnet.Token = token
	Mainnet.Lineage = relations
	Mainnet.GasToken = gas
}

// LoadGameConfig 启动时读取 data/game.json；不存在就写一份空模板。
// 读取失败不作为致命错误：保持全空配置，所有游戏操作被拒绝。
func LoadGameConfig() error {
	path := gameConfigPath()
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		tpl, _ := json.MarshalIndent(exampleGameConfig(), "", "  ")
		if werr := os.WriteFile(path, tpl, 0o644); werr != nil {
			return fmt.Errorf("写空模板 %s 失败：%w", path, werr)
		}
		applyGameConfig(exampleGameConfig())
		return nil
	}
	if err != nil {
		applyGameConfig(exampleGameConfig())
		return err
	}
	var g GameConfig
	if err := json.Unmarshal(b, &g); err != nil {
		applyGameConfig(exampleGameConfig())
		return fmt.Errorf("game.json 损坏：%w", err)
	}
	if err := ValidateGameConfig(g); err != nil {
		applyGameConfig(exampleGameConfig())
		return fmt.Errorf("game.json 无效：%w", err)
	}
	applyGameConfig(g)
	return nil
}

// CurrentGameStatus 返回给界面的游戏状态。
func CurrentGameStatus() GameStatus {
	g := CurrentGame()
	st := GameStatus{
		Ready:      GameReady(),
		Enabled:    g.Enabled,
		ChainID:    g.ChainID,
		Arena:      g.Arena,
		Token:      g.Token,
		Relations:  g.Relations,
		UplineOf:   g.UplineOf,
		GasToken:   g.GasToken,
		ConfigPath: gameConfigPath(),
	}
	if !st.Ready {
		st.Message = gameNotReadyMessage()
	}
	return st
}

// uplineSelector 解析 game.json 里的 uplineOf（只支持 函数名(address)）并返回选择器。
func uplineSelector() ([]byte, error) {
	g := CurrentGame()
	sig := strings.TrimSpace(g.UplineOf)
	if sig == "" {
		return nil, fmt.Errorf("上级查询函数未配置（game.json 的 uplineOf 留空）—— 等官方公布后填入，例如 masterOf(address)")
	}
	open := strings.Index(sig, "(")
	if open <= 0 || !strings.HasSuffix(sig, ")") {
		return nil, fmt.Errorf("uplineOf 格式应为 函数名(address)，收到 %q", sig)
	}
	args := strings.TrimSpace(sig[open+1 : len(sig)-1])
	if args != "address" {
		return nil, fmt.Errorf("uplineOf 目前只支持 函数名(address) 形式，收到 %q", sig)
	}
	name := strings.TrimSpace(sig[:open])
	if name == "" {
		return nil, fmt.Errorf("uplineOf 缺少函数名")
	}
	return crypto.Keccak256([]byte(name + "(address)"))[:4], nil
}

// uplineCalldata 构造查询某地址上级的 calldata。
func uplineCalldata(who common.Address) ([]byte, error) {
	sel, err := uplineSelector()
	if err != nil {
		return nil, err
	}
	return append(append([]byte{}, sel...), common.LeftPadBytes(who.Bytes(), 32)...), nil
}

// parseUpline 解析 eth_call 返回的地址。
func parseUpline(out []byte) (common.Address, error) {
	if len(out) < 32 {
		return common.Address{}, fmt.Errorf("查询上级返回为空（合约可能还没实现该函数）")
	}
	return common.BytesToAddress(out[:32]), nil
}

// queryUpline 按 game.json 里的 uplineOf 查询某地址的上级。
// 查询函数由官方合约决定（例如 masterOf(address)），公布前留空 → 返回明确错误。
func queryUpline(ctx context.Context, c *Chain, who common.Address) (common.Address, error) {
	if !GameReady() {
		return common.Address{}, fmt.Errorf("%s", gameNotReadyMessage())
	}
	if Mainnet.Lineage == (common.Address{}) {
		return common.Address{}, fmt.Errorf("关系合约未配置（game.json 的 relations 留空）—— 等官方公布后填入")
	}
	data, err := uplineCalldata(who)
	if err != nil {
		return common.Address{}, err
	}
	out, err := c.Call(ctx, Mainnet.Lineage, data)
	if err != nil {
		return common.Address{}, fmt.Errorf("查询上级失败：%w", err)
	}
	return parseUpline(out)
}

// ensureMasterUpline 校验主号是否已绑定上级。
// 主号没绑 → 只提示，程序绝不代绑任何地址或合约。
func ensureMasterUpline(ctx context.Context, c *Chain, master common.Address) error {
	up, err := queryUpline(ctx, c, master)
	if err != nil {
		return err
	}
	if up == (common.Address{}) {
		return fmt.Errorf("主号 %s 尚未绑定上级：请先手动完成主号的绑定（上级是谁由你自己决定），然后在页面重新点一次。本程序不会自动为主号绑定任何地址或合约", short(master))
	}
	return nil
}

// handleGame 返回当前游戏合约配置状态（只读）。
func (s *Server) handleGame(w http.ResponseWriter, r *http.Request) {
	s.writeJSON(w, 200, CurrentGameStatus())
}

// handleGameReload 重新读取 data/game.json，方便填完地址后不用重启。
func (s *Server) handleGameReload(w http.ResponseWriter, r *http.Request) {
	if err := LoadGameConfig(); err != nil {
		s.fail(w, 400, err)
		return
	}
	if GameReady() {
		s.st.Logf("ok", "游戏合约已载入：arena %s / token %s", short(Mainnet.Arena), short(Mainnet.Token))
	} else {
		s.st.Logf("warn", "游戏合约仍为空：%s", gameNotReadyMessage())
	}
	s.writeJSON(w, 200, CurrentGameStatus())
}

// handleRelationsCheck 查询主号当前绑定的上级（只读）。
// 空 = 未绑定：界面只提示，程序不代绑。
func (s *Server) handleRelationsCheck(w http.ResponseWriter, r *http.Request) {
	m := s.ks.Master()
	if m == nil {
		s.fail(w, 400, fmt.Errorf("还没有导入主号"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	up, err := queryUpline(ctx, s.chain, m.Address)
	if err != nil {
		s.fail(w, 400, err)
		return
	}
	s.writeJSON(w, 200, map[string]any{
		"ok":     true,
		"master": m.Address.Hex(),
		"upline": up.Hex(),
		"bound":  up != (common.Address{}),
	})
}
