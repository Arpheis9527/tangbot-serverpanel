package main

import (
	"context"
	"strings"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
)

// discoverContract 找主号以前部署过的本游戏合约。
//
// 合约是主号用 CREATE 部署的，地址 = CreateAddress(主号, nonce)，
// 所以按 nonce 从 0 扫到当前值，检查每个候选地址上的合约 config()：
//   config[0] 必须等于当前网络的 Arena，config[5] 必须等于主号
// 命中多个时取 nonce 最大的那个（最后部署的）。
//
// 这样同一套账号在另一台设备上登录查账时，会自动接上已有合约，
// 不会重复部署、也不会影响原来那台机器。
func (s *Server) discoverContract(ctx context.Context) (common.Address, error) {
	if s == nil || s.ks == nil || s.ks.Locked() {
		return common.Address{}, nil
	}
	master := s.ks.Master()
	if master == nil {
		return common.Address{}, nil
	}
	parsed, err := abi.JSON(strings.NewReader(squadABI))
	if err != nil {
		return common.Address{}, err
	}
	nonce, err := s.chain.PendingNonce(ctx, master.Address)
	if err != nil {
		return common.Address{}, err
	}
	net := s.run.Config()
	var best common.Address
	// 最多扫 200 个 nonce，够用又不至于太慢
	limit := nonce
	if limit > 200 {
		limit = 200
	}
	for n := uint64(0); n < limit; n++ {
		cand := crypto.CreateAddress(master.Address, n)
		code, err := s.chain.CodeAt(ctx, cand)
		if err != nil || len(code) == 0 {
			continue
		}
		in, err := parsed.Pack("config")
		if err != nil {
			continue
		}
		out, err := s.chain.Call(ctx, cand, in)
		if err != nil {
			continue
		}
		vals, err := parsed.Unpack("config", out)
		if err != nil || len(vals) < 7 {
			continue
		}
		addrAt := func(i int) common.Address {
			a, _ := vals[i].(common.Address)
			return a
		}
		if addrAt(0) != net.Arena {
			continue
		}
		if addrAt(5) != master.Address {
			continue
		}
		best = cand
	}
	return best, nil
}
