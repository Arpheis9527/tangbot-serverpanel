package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum/common"
)

// handleSpeedUpPending 用同一 nonce、更高 gas 重发卡住的交易（替换）。
func (s *Server) handleSpeedUpPending(w http.ResponseWriter, r *http.Request) {
	var out struct {
		Hash     string `json:"hash"`
		Contract string `json:"contract,omitempty"`
		GasPrice string `json:"gasPrice"`
	}
	err := s.busy("加速交易", func(ctx context.Context) error {
		h, contract, price, err := s.run.SpeedUpPending(ctx)
		if err != nil {
			return err
		}
		out.Hash = h.Hex()
		if contract != (common.Address{}) {
			out.Contract = contract.Hex()
		}
		out.GasPrice = formatUnits(price, 9)
		return nil
	})
	if err != nil {
		s.fail(w, 400, err)
		return
	}
	if out.Contract != "" {
		s.st.Logf("ok", "已用 %s gwei 重发；部署完成后的合约地址是 %s，请到设置里载入", out.GasPrice, out.Contract)
	} else {
		s.st.Logf("ok", "已用 %s gwei 重发卡住的交易，等待上链", out.GasPrice)
	}
	s.writeJSON(w, 200, out)
}

// handleCancelTransaction 撤回（取消）卡住的交易。
func (s *Server) handleCancelTransaction(w http.ResponseWriter, r *http.Request) {
	var out struct {
		Hash     string `json:"hash"`
		GasPrice string `json:"gasPrice"`
	}
	err := s.busy("撤回交易", func(ctx context.Context) error {
		h, price, err := s.run.CancelPending(ctx)
		if err != nil {
			return err
		}
		out.Hash = h.Hex()
		out.GasPrice = formatUnits(price, 9)
		return nil
	})
	if err != nil {
		s.fail(w, 400, err)
		return
	}
	s.st.Logf("ok", "已用 %s gwei 发出撤回交易，等上链后原交易作废", out.GasPrice)
	s.writeJSON(w, 200, out)
}

// handleCancelRedeploy 撤回卡住的部署交易，并重新部署一份新合约。
func (s *Server) handleCancelRedeploy(w http.ResponseWriter, r *http.Request) {
	var out struct {
		CancelHash string `json:"cancelHash"`
		GasPrice   string `json:"gasPrice"`
		Contract   string `json:"contract"`
	}
	err := s.busy("撤回并重新部署", func(ctx context.Context) error {
		h, price, addr, err := s.run.CancelAndRedeploy(ctx)
		if err != nil {
			return err
		}
		out.CancelHash = h.Hex()
		out.GasPrice = formatUnits(price, 9)
		if addr != (common.Address{}) {
			out.Contract = addr.Hex()
		}
		return s.saveConnection()
	})
	if err != nil {
		s.fail(w, 400, err)
		return
	}
	s.st.Logf("ok", "已撤回原交易，并部署新合约 %s", out.Contract)
	s.writeJSON(w, 200, out)
}

// handleDeployForce 强制重新部署：忽略"上一笔交易待确认"的拦截，用链上已确认 nonce 直接部署。
// 上级只能是本组主号，且主号必须先绑定上级；不提供任何自动绑定。
func (s *Server) handleDeployForce(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Shifu string `json:"shifu"`
	}
	if err := s.body(r, &b); err != nil {
		s.fail(w, 400, err)
		return
	}
	master := s.ks.Master()
	if master == nil {
		s.fail(w, 400, fmt.Errorf("当前组没有主号，先导入主号"))
		return
	}
	if strings.TrimSpace(b.Shifu) != "" {
		a, err := parseAddr(b.Shifu)
		if err != nil {
			s.fail(w, 400, err)
			return
		}
		if a != master.Address {
			s.fail(w, 400, fmt.Errorf("小号只能绑定本组主号 %s：请求里的上级是 %s，已拒绝", short(master.Address), short(a)))
			return
		}
	}
	shifu := master.Address
	err := s.busy("强制重新部署", func(ctx context.Context) error {
		if !GameReady() {
			return fmt.Errorf("%s", gameNotReadyMessage())
		}
		if err := ensureMasterUpline(ctx, s.chain, master.Address); err != nil {
			return err
		}
		// 把旧的待确认记录挪走，绕过"上一笔交易尚未确认"的拦截。
		journal := s.ks.Path() + ".pending.json"
		if _, serr := os.Stat(journal); serr == nil {
			bak := journal + ".bak-" + time.Now().Format("20060102-150405")
			if err := os.Rename(journal, bak); err != nil {
				return fmt.Errorf("无法移走旧的待确认记录：%w", err)
			}
			s.st.Logf("", "已把旧的待确认记录移到 %s", filepath.Base(bak))
		}
		nonce, err := s.chain.LatestNonce(ctx, master.Address)
		if err != nil {
			return fmt.Errorf("读取链上 nonce 失败：%w", err)
		}
		s.st.Logf("warn", "强制重新部署：nonce %d，上级 %s", nonce, shifu.Hex())
		addr, err := DeploySquadAt(ctx, s.chain, master, Mainnet, shifu, nonce)
		if err != nil {
			return err
		}
		if err := s.run.attach(ctx, addr, shifu); err != nil {
			return err
		}
		if err := s.saveConnection(); err != nil {
			return err
		}
		s.st.Logf("ok", "新合约已部署并连接：%s", addr.Hex())
		return nil
	})
	if err != nil {
		s.fail(w, 400, err)
		return
	}
	s.ok(w)
}

// handleBusyReset 解除"批量已结束但仍显示忙碌"的卡死状态。
func (s *Server) handleBusyReset(w http.ResponseWriter, r *http.Request) {
	if s.batch.Running() {
		if since := s.st.BusySince(); since.IsZero() || time.Since(since) > 2*time.Minute {
			s.st.Logf("warn", "手动强制结束卡住的批量")
			s.batch.Stop()
			time.Sleep(500 * time.Millisecond)
		} else {
			s.fail(w, 400, fmt.Errorf("批量还在正常运行，先点停止"))
			return
		}
	}
	s.batch.forceIdle()
	if busy := s.st.Busy(); busy != "" {
		s.st.Logf("warn", "手动解除忙碌状态：%s", busy)
		s.st.Idle()
	}
	s.ok(w)
}

// WatchStuckBusy 兜底：某个操作超过 12 分钟没结束（RPC 卡住等）时自动解除忙碌。
func (s *Server) WatchStuckBusy(ctx context.Context) {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			busy := s.st.Busy()
			if busy == "" {
				continue
			}
			since := s.st.BusySince()
			if since.IsZero() || time.Since(since) < 12*time.Minute {
				continue
			}
			if busy == "批量运行" && s.batch.Running() {
				s.st.Logf("warn", "批量运行超过 12 分钟没有结束，强制停止并复位（可重新操作）")
				s.batch.Stop()
				s.batch.forceIdle()
				s.st.Idle()
				continue
			}
			s.st.Logf("warn", "「%s」超过 12 分钟没有结束，自动解除忙碌状态（可重新操作）", busy)
			s.st.Idle()
		}
	}
}

// BindingMismatch 是一个绑错上级的账号。
type BindingMismatch struct {
	Address string `json:"address"`
	Bound   string `json:"bound"`
}

// handleBindingsCheck 只读检查：小号是否都绑到本组主号、主号自己是否已绑上级。
// 只报告，不自动绑定任何关系。
func (s *Server) handleBindingsCheck(w http.ResponseWriter, r *http.Request) {
	if s.ks.Locked() {
		s.fail(w, 400, fmt.Errorf("先解锁"))
		return
	}
	if !GameReady() {
		s.fail(w, 400, fmt.Errorf("%s", gameNotReadyMessage()))
		return
	}
	if _, err := uplineSelector(); err != nil {
		s.fail(w, 400, err)
		return
	}
	master := s.ks.Master()
	if master == nil {
		s.fail(w, 400, fmt.Errorf("密钥库里没有主号"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	var addrs []common.Address
	for _, st := range s.ks.Seats() {
		if st.Address != master.Address {
			addrs = append(addrs, st.Address)
		}
	}
	all := append(append([]common.Address{}, addrs...), master.Address)
	datas := make([][]byte, len(all))
	for i, a := range all {
		d, err := uplineCalldata(a)
		if err != nil {
			s.fail(w, 400, err)
			return
		}
		datas[i] = d
	}
	out, errs := s.chain.CallBatch(ctx, Mainnet.Lineage, datas)
	var unbound []string
	var wrong []BindingMismatch
	for i, a := range addrs {
		if errs[i] != nil {
			s.fail(w, 400, fmt.Errorf("读取 %s 的上级失败：%w", short(a), errs[i]))
			return
		}
		up, err := parseUpline(out[i])
		if err != nil {
			s.fail(w, 400, err)
			return
		}
		if up == (common.Address{}) {
			unbound = append(unbound, a.Hex())
			continue
		}
		if up != master.Address {
			wrong = append(wrong, BindingMismatch{Address: a.Hex(), Bound: up.Hex()})
		}
	}
	masterBound := true
	masterBoundTo := ""
	if len(all) > 0 {
		mi := len(all) - 1
		if errs[mi] != nil {
			s.fail(w, 400, fmt.Errorf("读取主号上级失败：%w", errs[mi]))
			return
		}
		up, err := parseUpline(out[mi])
		if err != nil {
			s.fail(w, 400, err)
			return
		}
		if up == (common.Address{}) {
			masterBound = false
		} else {
			masterBoundTo = up.Hex()
		}
	}
	s.writeJSON(w, 200, map[string]any{
		"ok":            len(unbound) == 0 && len(wrong) == 0 && masterBound,
		"expected":      master.Address.Hex(),
		"checked":       len(addrs),
		"unbound":       unbound,
		"mismatches":    wrong,
		"masterBound":   masterBound,
		"masterBoundTo": masterBoundTo,
	})
}
