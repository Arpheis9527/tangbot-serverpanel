package main

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/tyler-smith/go-bip39"
)

type DerivedWallet struct {
	Address string `json:"address"`
	Label   string `json:"label"`
	Path    string `json:"path"`
}

type MnemonicSource struct {
	ID        string          `json:"id"`
	Label     string          `json:"label"`
	NextIndex int             `json:"nextIndex"`
	Wallets   []DerivedWallet `json:"wallets"`
}

type DeriveSavedRequest struct {
	Source   string `json:"source"`
	Start    int    `json:"start"`
	Count    int    `json:"count"`
	Label    string `json:"label"`
	Password string `json:"password"`
}

// DeriveMnemonicRequest 直接拿一份助记词派生账号（助记词还没导入过时用）。
type DeriveMnemonicRequest struct {
	Mnemonic string `json:"mnemonic"`
	Start    int    `json:"start"`
	Count    int    `json:"count"`
	Label    string `json:"label"`
	Kind     string `json:"kind"`
	Password string `json:"password"`
}

func validateDerivation(start, count int) error {
	if count < 1 || count > 500 {
		return fmt.Errorf("数量须为 1 到 500")
	}
	if start < 0 {
		return fmt.Errorf("起始序号不能是负数")
	}
	if uint64(start)+uint64(count) > 1<<31 {
		return fmt.Errorf("派生序号须在 0–2147483647 内")
	}
	return nil
}

func wipeSeats(seats []*Seat) {
	for _, seat := range seats {
		seat.clear()
	}
}

func resolveVault(sec *vaultSecret) ([]*Seat, []MnemonicSource, error) {
	var seats []*Seat
	var sources []MnemonicSource
	groups := map[string]int{}
	for _, e := range sec.Seats {
		key, addr, err := e.resolve()
		if err != nil {
			wipeSeats(seats)
			return nil, nil, fmt.Errorf("第 %d 个号解析失败", e.Index)
		}
		seats = append(seats, &Seat{Index: e.Index, Kind: e.Kind, Source: e.source(), Label: e.Label, Address: addr, key: key})
		if e.Mnemonic == "" {
			continue
		}
		mnemonic := strings.Join(strings.Fields(e.Mnemonic), " ")
		i, ok := groups[mnemonic]
		if !ok {
			i = len(sources)
			groups[mnemonic] = i
			sources = append(sources, MnemonicSource{ID: addr.Hex(), Label: e.Label})
		}
		path := e.Path
		if path == "" {
			path = defaultPath
		}
		sources[i].Wallets = append(sources[i].Wallets, DerivedWallet{Address: addr.Hex(), Label: e.Label, Path: path})
		if suffix, ok := strings.CutPrefix(path, "m/44'/60'/0'/0/"); ok {
			if n, err := strconv.Atoi(suffix); err == nil && n >= 0 && n < 1<<31 {
				sources[i].NextIndex = max(sources[i].NextIndex, n+1)
			}
		}
	}
	return seats, sources, nil
}

func (k *Keystore) MnemonicSources() []MnemonicSource {
	k.mu.RLock()
	defer k.mu.RUnlock()
	if k.locked {
		return nil
	}
	out := append([]MnemonicSource{}, k.sources...)
	for i := range out {
		out[i].Wallets = append([]DerivedWallet{}, out[i].Wallets...)
	}
	return out
}

func (k *Keystore) DeriveSaved(req DeriveSavedRequest) (int, error) {
	if err := validateDerivation(req.Start, req.Count); err != nil {
		return 0, err
	}
	if !common.IsHexAddress(req.Source) {
		return 0, fmt.Errorf("请选择已导入的助记词组")
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	release, err := lockVault(k.path)
	if err != nil {
		return 0, err
	}
	defer release()
	if k.locked {
		return 0, fmt.Errorf("请先解锁密钥文件")
	}
	if err := k.reloadLocked(); err != nil {
		return 0, err
	}
	if k.vault == nil {
		return 0, fmt.Errorf("请先在终端导入账号")
	}
	plain, err := decrypt(k.vault, req.Password)
	if err != nil {
		return 0, err
	}
	defer wipe(plain)
	var sec vaultSecret
	if err := json.Unmarshal(plain, &sec); err != nil {
		return 0, fmt.Errorf("密钥文件内容损坏")
	}
	var mnemonic string
	have := map[common.Address]bool{}
	for _, e := range sec.Seats {
		key, a, err := e.resolve()
		wipeKey(key)
		if err != nil {
			return 0, fmt.Errorf("已有账号解析失败")
		}
		have[a] = true
		if strings.EqualFold(a.Hex(), req.Source) {
			mnemonic = e.Mnemonic
		}
	}
	if mnemonic == "" {
		return 0, fmt.Errorf("此账号没有已保存的助记词，私钥账号不能派生")
	}
	prefix := strings.TrimSpace(req.Label)
	if prefix == "" {
		prefix = "派生钱包"
	}
	added := 0
	var newSeats []*Seat
	var newWallets []DerivedWallet
	for i := req.Start; i < req.Start+req.Count; i++ {
		path := fmt.Sprintf("m/44'/60'/0'/0/%d", i)
		key, a, err := derive(mnemonic, path)
		if err != nil {
			wipeKey(key)
			return 0, fmt.Errorf("派生序号 %d 失败", i)
		}
		if have[a] {
			wipeKey(key)
			continue
		}
		label := fmt.Sprintf("%s %d", prefix, i)
		sec.Seats = append(sec.Seats, secretSeat{Index: len(sec.Seats), Kind: "member", Label: label, Mnemonic: mnemonic, Path: path})
		have[a] = true
		added++
		newSeats = append(newSeats, &Seat{
			Index: len(sec.Seats) - 1, Kind: "member", Source: "mnemonic",
			Label: label, Address: a, key: key,
		})
		newWallets = append(newWallets, DerivedWallet{Address: a.Hex(), Label: label, Path: path})
	}
	if added == 0 {
		return 0, nil
	}
	if err := k.persist(&sec, req.Password); err != nil {
		wipeSeats(newSeats)
		return 0, err
	}
	if k.locked {
		wipeSeats(newSeats)
		return added, nil
	}
	// 只追加，不重建：正在跑的批量可能还握着旧 Seat 指针，清空会抹掉它们的密钥
	k.seats = append(k.seats, newSeats...)
	srcID := common.HexToAddress(req.Source)
	next := 0
	for _, w := range newWallets {
		if n := derivePathIndex(w.Path); n+1 > next {
			next = n + 1
		}
	}
	merged := false
	for i := range k.sources {
		if common.HexToAddress(k.sources[i].ID) != srcID {
			continue
		}
		k.sources[i].Wallets = append(k.sources[i].Wallets, newWallets...)
		if next > k.sources[i].NextIndex {
			k.sources[i].NextIndex = next
		}
		merged = true
		break
	}
	if !merged {
		k.sources = append(k.sources, MnemonicSource{
			ID: srcID.Hex(), Label: prefix, Wallets: newWallets, NextIndex: next,
		})
	}
	k.lastTouch = time.Now()
	return added, nil
}

// DeriveMnemonic 用一份助记词派生若干账号并加密保存。
// 和 DeriveSaved 的区别：不需要助记词已经在密钥文件里，第一次导入就能用。
// 返回新增的地址（重复的会跳过）。
func (k *Keystore) DeriveMnemonic(req DeriveMnemonicRequest) ([]string, error) {
	if err := validateDerivation(req.Start, req.Count); err != nil {
		return nil, err
	}
	words := strings.Join(strings.Fields(strings.ToLower(req.Mnemonic)), " ")
	if words == "" {
		return nil, fmt.Errorf("请填写助记词")
	}
	if !bip39.IsMnemonicValid(words) {
		return nil, fmt.Errorf("助记词校验不过，请检查单词拼写和顺序")
	}
	kind := strings.ToLower(strings.TrimSpace(req.Kind))
	if kind == "" {
		kind = "member"
	}
	if kind != "member" && kind != "master" {
		return nil, fmt.Errorf("类型只能是主号或队员")
	}
	if req.Password == "" {
		return nil, fmt.Errorf("请输入密钥文件密码")
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	release, err := lockVault(k.path)
	if err != nil {
		return nil, err
	}
	defer release()
	if k.locked {
		return nil, fmt.Errorf("请先解锁密钥文件")
	}
	if err := k.reloadLocked(); err != nil {
		return nil, err
	}
	if k.vault == nil {
		return nil, fmt.Errorf("密钥文件不存在")
	}
	plain, err := decrypt(k.vault, req.Password)
	if err != nil {
		return nil, err
	}
	defer wipe(plain)
	var sec vaultSecret
	if err := json.Unmarshal(plain, &sec); err != nil {
		return nil, fmt.Errorf("密钥文件内容损坏")
	}
	have := map[common.Address]bool{}
	hasMaster := false
	srcID := common.Address{}
	for _, e := range sec.Seats {
		key, a, err := e.resolve()
		wipeKey(key)
		if err != nil {
			return nil, fmt.Errorf("已有账号解析失败")
		}
		have[a] = true
		if e.Kind == "master" {
			hasMaster = true
		}
		// 同一份助记词在 sources 里用"第一个地址"当 ID
		if e.Mnemonic != "" && srcID == (common.Address{}) &&
			strings.Join(strings.Fields(e.Mnemonic), " ") == words {
			srcID = a
		}
	}
	if kind == "master" && hasMaster {
		return nil, fmt.Errorf("这组已经有主号了，派生只能加成队员")
	}
	prefix := strings.TrimSpace(req.Label)
	if prefix == "" {
		prefix = "派生钱包"
	}
	var added []string
	var newSeats []*Seat
	var newWallets []DerivedWallet
	for i := req.Start; i < req.Start+req.Count; i++ {
		path := fmt.Sprintf("m/44'/60'/0'/0/%d", i)
		key, a, err := derive(words, path)
		if err != nil {
			wipeKey(key)
			return nil, fmt.Errorf("派生序号 %d 失败", i)
		}
		if have[a] {
			wipeKey(key)
			continue
		}
		seatKind := kind
		if len(added) > 0 {
			seatKind = "member" // 一次最多派生一个主号
		}
		label := fmt.Sprintf("%s %d", prefix, i)
		sec.Seats = append(sec.Seats, secretSeat{
			Index:    len(sec.Seats),
			Kind:     seatKind,
			Label:    label,
			Mnemonic: words,
			Path:     path,
		})
		have[a] = true
		added = append(added, a.Hex())
		newSeats = append(newSeats, &Seat{
			Index: len(sec.Seats) - 1, Kind: seatKind, Source: "mnemonic",
			Label: label, Address: a, key: key,
		})
		newWallets = append(newWallets, DerivedWallet{Address: a.Hex(), Label: label, Path: path})
	}
	if len(newSeats) == 0 {
		return nil, nil
	}
	if err := k.persist(&sec, req.Password); err != nil {
		wipeSeats(newSeats)
		return nil, err
	}
	if k.locked {
		wipeSeats(newSeats)
		return added, nil
	}
	// 只"追加"新号，不重建/清空已有 Seat：正在跑的批量手里可能还握着旧 Seat 指针，
	// 清空会把它们的密钥抹掉（参考 dreambot 的 patch_derive_seat2）。
	k.seats = append(k.seats, newSeats...)
	if srcID == (common.Address{}) {
		srcID = newSeats[0].Address
	}
	next := 0
	for _, w := range newWallets {
		if n := derivePathIndex(w.Path); n+1 > next {
			next = n + 1
		}
	}
	merged := false
	for i := range k.sources {
		if common.HexToAddress(k.sources[i].ID) != srcID {
			continue
		}
		k.sources[i].Wallets = append(k.sources[i].Wallets, newWallets...)
		if next > k.sources[i].NextIndex {
			k.sources[i].NextIndex = next
		}
		merged = true
		break
	}
	if !merged {
		k.sources = append(k.sources, MnemonicSource{
			ID: srcID.Hex(), Label: newWallets[0].Label,
			Wallets: newWallets, NextIndex: next,
		})
	}
	k.lastTouch = time.Now()
	return added, nil
}

// derivePathIndex 取 m/44'/60'/0'/0/i 里的 i，用来算"下一个序号"。
func derivePathIndex(path string) int {
	i := strings.LastIndex(path, "/")
	if i < 0 {
		return 0
	}
	var n int
	if _, err := fmt.Sscanf(path[i+1:], "%d", &n); err != nil {
		return 0
	}
	return n
}
