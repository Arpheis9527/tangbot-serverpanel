package main

import (
	"context"
	"fmt"
	"math/big"
	"strings"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
)

// entryFeeWei 是一次入场费（凌烟阁：90 FT），与官方阁规一致。
// 该值会在拿到 ABI 后改为从合约读取（以合约参数为准）。
var entryFeeWei = new(big.Int).Mul(big.NewInt(90), new(big.Int).Exp(big.NewInt(10), big.NewInt(18), nil))

var extraReadABI = func() abi.ABI {
	a, err := abi.JSON(strings.NewReader(`[
 {"type":"function","name":"jiaziCount","inputs":[{"type":"address"}],"outputs":[{"type":"uint256"}]},
 {"type":"function","name":"masterOf","inputs":[{"type":"address"}],"outputs":[{"type":"address"}]},
 {"type":"function","name":"allowance","inputs":[{"type":"address"},{"type":"address"}],"outputs":[{"type":"uint256"}]},
 {"type":"function","name":"jiaziPage","inputs":[{"type":"address"},{"type":"uint256"},{"type":"uint256"}],"outputs":[{"type":"tuple[]","components":[{"name":"index","type":"uint256"},{"name":"roundId","type":"uint256"},{"name":"validDays","type":"uint256"},{"name":"released","type":"uint256"},{"name":"claimedDays","type":"uint256"},{"name":"claimableAmount","type":"uint256"}]},{"type":"uint256"}]}
 ]`))
	if err != nil {
		panic(err)
	}
	return a
}()

type JiaziRow struct {
	Index           *big.Int
	RoundID         *big.Int `abi:"roundId"`
	ValidDays       *big.Int
	Released        *big.Int
	ClaimedDays     *big.Int
	ClaimableAmount *big.Int
}

func (s *Squad) readExtra(ctx context.Context, to common.Address, method string, args ...any) ([]any, error) {
	data, err := extraReadABI.Pack(method, args...)
	if err != nil {
		return nil, err
	}
	out, err := s.chain.Call(ctx, to, data)
	if err != nil {
		return nil, err
	}
	return extraReadABI.Unpack(method, out)
}
// jiaziAdvanceDays 数这个号有几笔甲子俸"今天推进过"（有效日 ≥ 1）。
// 当日甲子俸 = 200/60 × 笔数；创建于今天的笔数是 0，不会算进来。
func (s *Squad) jiaziAdvanceDays(ctx context.Context, who common.Address) (int, error) {
	out, err := s.readExtra(ctx, Mainnet.Arena, "jiaziPage", who, new(big.Int).SetUint64(0), big.NewInt(64))
	if err != nil {
		return 0, err
	}
	rows := *abi.ConvertType(out[0], new([]JiaziRow)).(*[]JiaziRow)
	n := 0
	for _, row := range rows {
		if row.ValidDays != nil && row.ValidDays.Uint64() >= 1 {
			n++
		}
	}
	if total, ok := out[1].(*big.Int); ok && total.Uint64() > 64 {
		return n, fmt.Errorf("甲子俸有 %s 笔，超过一页，只算了前 64 笔", total)
	}
	return n, nil
}

func (s *Squad) HarvestJiaziPages(ctx context.Context, master *Seat, who []common.Address) error {
	if len(who) == 0 {
		var err error
		who, err = s.Members(ctx)
		if err != nil {
			return err
		}
	}
	for from := uint64(0); ; from += 64 {
		if err := ctx.Err(); err != nil {
			return err
		}
		more := false
		var payable []common.Address
		for _, a := range who {
			out, err := s.readExtra(ctx, Mainnet.Arena, "jiaziPage", a, new(big.Int).SetUint64(from), big.NewInt(64))
			if err != nil {
				return fmt.Errorf("读取 %s 甲子俸第 %d 页失败：%w", short(a), from/64+1, err)
			}
			total := out[1].(*big.Int)
			if !total.IsUint64() {
				return fmt.Errorf("甲子俸数量异常")
			}
			if total.Uint64() > from+64 {
				more = true
			}
			rows := *abi.ConvertType(out[0], new([]JiaziRow)).(*[]JiaziRow)
			for _, row := range rows {
				if row.ClaimableAmount.Sign() > 0 {
					payable = append(payable, a)
					break
				}
			}
		}
		for limit := gatherGroupSize; len(payable) > 0; {
			n, _, err := s.sendHarvestPrefix(ctx, master, payable[:min(limit, len(payable))], new(big.Int).SetUint64(from))
			if err != nil {
				return err
			}
			payable, limit = payable[n:], n
		}
		if !more {
			return nil
		}
	}
}
// 一个号一天的入场额度：每场从余额里划 100，一天最多 12 场。
// 合约里 prepareAll 也是按这个数授权，检测时口径必须一致，
// 否则额度只剩一点点时会被判定"准备完成"，打到一半就进不去了。
var arenaDailyAllowanceWei = new(big.Int).Mul(entryFeeWei, big.NewInt(MaxMatchesPerDay))

func (s *Squad) VerifyPrepared(ctx context.Context, who ...common.Address) error {
	for _, a := range who {
		if err := s.requireDelegated(ctx, a); err != nil {
			return err
		}
		bound, err := queryUpline(ctx, s.chain, a)
		if err != nil {
			return err
		}
		allowance, err := s.readExtra(ctx, Mainnet.Token, "allowance", a, Mainnet.Arena)
		if err != nil {
			return err
		}
		if bound == (common.Address{}) || allowance[0].(*big.Int).Cmp(arenaDailyAllowanceWei) < 0 {
			return fmt.Errorf("%s 准备未完成（上级未绑定或今日入场额度不足 12 场），请检查后重试", short(a))
		}
	}
	return nil
}

func validateShifu(ctx context.Context, c *Chain, shifu common.Address) error {
	up, err := queryUpline(ctx, c, shifu)
	if err != nil {
		return fmt.Errorf("核验上级资格失败：%w", err)
	}
	if up == (common.Address{}) {
		return fmt.Errorf("主号 %s 尚未绑定上级：请先手动完成主号的绑定，再回来重试。本程序不会自动为主号绑定任何地址或合约", short(shifu))
	}
	return nil
}
