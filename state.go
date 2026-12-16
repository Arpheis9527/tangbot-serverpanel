package main

import (
	"context"
	"fmt"
	"maps"
	"sync"
	"time"

	"github.com/ethereum/go-ethereum/common"
)

const mainnetChainID int64 = 6714

// appVersion 显示在界面上，方便确认跑的哪一版。
const appVersion = "v0.1.1"

// versionCode 用于更新检查：清单里的 versionCode 必须严格大于它才会提示升级。
// 发版时 versionCode 必须和清单一起加一，否则会反复提示同一个版本。
const versionCode = 101

// Mainnet 的游戏地址默认全部为空。
// 真实地址由 data/game.json 加载（LoadGameConfig），填齐之前任何游戏写操作都会被拒绝。
var Mainnet = &Network{
	Label:    "凌烟阁 · 待公布",
	Arena:    common.Address{},
	Token:    common.Address{},
	Lineage:  common.Address{},
	GasToken: common.HexToAddress(defaultGasToken),
}

type Network struct {
	Label    string         `json:"label"`
	Arena    common.Address `json:"arena"`
	Token    common.Address `json:"token"`
	Lineage  common.Address `json:"lineage"`
	GasToken common.Address `json:"gasToken"`
}

type Line struct {
	At   string `json:"at"`
	Kind string `json:"kind"`
	Text string `json:"text"`
}

type View struct {
	Mandates            *MandateSnapshot    `json:"mandates,omitempty"`
	MandateError        string              `json:"mandateError,omitempty"`
	TodayWins           *uint64             `json:"todayWins"`
	TodayError          string              `json:"todayError,omitempty"`
	ChampionshipsError  string              `json:"championshipsError,omitempty"`
	MasterChampionships *string             `json:"masterChampionships"`
	SystemName          string              `json:"systemName"`
	DataDir             string              `json:"dataDir"`
	TestMode            bool                `json:"testMode"`
	DetailsUpdated      string              `json:"detailsUpdated,omitempty"`
	BalancesUpdated     string              `json:"balancesUpdated,omitempty"`
	BalanceError        string              `json:"balanceError,omitempty"`
	VaultPath           string              `json:"vaultPath"`
	Pending             *PendingTransaction `json:"pending,omitempty"`
	PendingError        string              `json:"pendingError,omitempty"`
	MnemonicSources     []MnemonicSource    `json:"mnemonicSources"`
	ImportCommands      map[string]string   `json:"importCommands"`
	Settings            Settings            `json:"settings"`
	Locked              bool                `json:"locked"`
	LockIn              int                 `json:"lockIn"`
	HasVault            bool                `json:"hasVault"`
	Game                GameStatus          `json:"game"`

	MasterReady     bool            `json:"masterReady"`
	Delegations     map[string]bool `json:"delegations"`
	DelegationError string          `json:"delegationError,omitempty"`
	Busy            string          `json:"busy"`
	Contract        string          `json:"contract"`
	Net             string          `json:"net"`
	Block           uint64          `json:"block"`
	Seats           []VaultMeta     `json:"seats"`
	Master          string          `json:"master"`
	Config          *Config         `json:"config"`
	Overview        *Overview       `json:"overview"`
	Rows            []*Pulse        `json:"rows"`
	Batch           Progress        `json:"batch"`
	Log             []Line          `json:"log"`
	GasPrice        string          `json:"gasPrice"`
	Version         string          `json:"version"`
}

type State struct {
	idleReadCancel context.CancelFunc
	closing        bool
	mu             sync.RWMutex
	v              View
	logs           []Line
	busyAt         time.Time
}

func NewState() *State {
	return &State{v: View{Locked: true, Net: Mainnet.Label}}
}

func (s *State) Snapshot() View {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := s.v
	out.TestMode = testMode
	out.Log = make([]Line, len(s.logs))
	copy(out.Log, s.logs)
	out.Seats = append([]VaultMeta(nil), s.v.Seats...)
	out.Rows = append([]*Pulse(nil), s.v.Rows...)
	out.Delegations = maps.Clone(s.v.Delegations)
	return out
}

func (s *State) Set(fn func(v *View)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fn(&s.v)
}

func (s *State) Logf(kind, format string, args ...any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	line := Line{At: time.Now().Format("15:04:05"), Kind: kind, Text: fmt.Sprintf(format, args...)}

	if len(s.logs) > 0 && s.logs[0].Text == line.Text {
		s.logs[0].At = line.At
		return
	}
	s.logs = append([]Line{line}, s.logs...)
	if len(s.logs) > 200 {
		s.logs = s.logs[:200]
	}
}

func (s *State) beginIdleRead(parent context.Context) (context.Context, func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closing || s.v.Busy != "" || s.idleReadCancel != nil {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(parent, 75*time.Second)
	s.idleReadCancel = cancel
	return ctx, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		cancel()
		s.idleReadCancel = nil
	}
}

func (s *State) TryBusy(what string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closing || s.v.Busy != "" {
		return false
	}
	if s.idleReadCancel != nil {
		s.idleReadCancel()
	}
	s.v.Busy = what
	s.busyAt = time.Now()
	return true
}

func (s *State) Idle() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.v.Busy = ""
	s.busyAt = time.Time{}
}

// BusySince 返回当前忙碌状态的开始时间。
func (s *State) BusySince() time.Time {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.busyAt
}

func (s *State) Busy() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.v.Busy
}

func (s *State) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closing = true
	if s.idleReadCancel != nil {
		s.idleReadCancel()
	}
}
