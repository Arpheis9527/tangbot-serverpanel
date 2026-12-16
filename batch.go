package main

import (
	"strings"
	"context"
	"fmt"
	"math/big"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
)

const gatherGroupSize = 48

// dailyIncome 按官网规则算一个号的当日收入（不含师父的敬师礼）。
// 彩头 0.8×(场次−夺冠) / 师承 0.4×场次 / 甲子俸 200÷60×推进笔数
func dailyIncome(matches, wins, advanced, _ int) float64 {
	return 0.8*float64(max(0, matches-wins)) + 0.4*float64(matches) + (200.0/60.0)*float64(advanced)
}

type Plan struct {
	EntryMode string
	Rounds    int

	Who []common.Address
}

type Progress struct {
	Reason    string `json:"reason,omitempty"`
	Running   bool   `json:"running"`
	Round     int    `json:"round"`
	Rounds    int    `json:"rounds"`
	Step      string `json:"step"`
	Harvested string `json:"harvested"`
	Skipped   int    `json:"skipped"`
	Entered   int    `json:"entered"`
}

type Batch struct {
	mu     sync.Mutex
	run    *Runner
	st     *State
	cancel context.CancelFunc
	prog   Progress
}

func NewBatch(r *Runner, st *State) *Batch {
	return &Batch{run: r, st: st}
}

func (b *Batch) Running() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.prog.Running
}

func (b *Batch) set(fn func(p *Progress)) {
	b.mu.Lock()
	fn(&b.prog)
	p := b.prog
	b.mu.Unlock()
	b.st.Set(func(v *View) { v.Batch = p })
}

func (b *Batch) Stop() {
	b.mu.Lock()
	c := b.cancel
	b.mu.Unlock()
	if c != nil {
		b.st.Logf("warn", "收到停止，等当前这一步做完")
		c()
	}
}

// forceIdle 强制把批量状态置为未运行（只用于卡死兜底）。
func (b *Batch) forceIdle() {
	b.mu.Lock()
	b.cancel = nil
	b.mu.Unlock()
	b.set(func(pr *Progress) {
		pr.Running = false
		if pr.Step == "" {
			pr.Step = "已结束"
		}
	})
}

func (b *Batch) Start(p Plan) error {
	if p.EntryMode != "" && p.EntryMode != "flexible" && p.EntryMode != "together" {
		return fmt.Errorf("入场方式无效")
	}
	if p.Rounds <= 0 || p.Rounds > MaxMatchesPerDay {
		return fmt.Errorf("局数要在 1 到 %d 之间", MaxMatchesPerDay)
	}
	if _, _, err := b.run.ready(); err != nil {
		return err
	}
	if !GameReady() {
		return fmt.Errorf("%s", gameNotReadyMessage())
	}
	if err := b.masterUplineError(); err != nil {
		return err
	}
	b.mu.Lock()
	if b.prog.Running {
		b.mu.Unlock()
		return fmt.Errorf("已经在跑了")
	}
	if !b.st.TryBusy("批量运行") {
		b.mu.Unlock()
		return fmt.Errorf("有其他操作正在进行")
	}
	ctx, cancel := context.WithCancel(context.Background())
	b.cancel = cancel
	b.prog = Progress{Running: true, Rounds: p.Rounds, Step: "准备"}
	b.mu.Unlock()

	go func() {
		defer cancel()
		defer b.finish()
		b.loop(ctx, p)
		b.set(func(pr *Progress) {
			pr.Running = false
			pr.Step = "结束"
		})
		b.mu.Lock()
		b.cancel = nil
		b.mu.Unlock()
	}()
	return nil
}

const MaxMatchesPerDay = 12

// masterUplineError 主号未绑定上级时返回提示（自动化暂停，不代绑）。
func (b *Batch) masterUplineError() error {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	return b.run.requireMasterUpline(ctx)
}

func (b *Batch) loop(ctx context.Context, p Plan) {
	sq, master, err := b.run.ready()
	if err != nil {
		b.st.Logf("bad", "%v", err)
		return
	}
	arena := b.run.Config().Arena
	who, err := sq.Members(ctx)
	if err != nil {
		b.st.Logf("bad", "读取名册失败：%v", err)
		return
	}
	who = b.run.ks.localRoster(who)
	if len(p.Who) > 0 {
		roster := map[common.Address]bool{}
		for _, a := range who {
			roster[a] = true
		}
		who = nil
		for _, a := range p.Who {
			if !roster[a] {
				b.st.Logf("bad", "%s 不在本地账号或链上名册，已停止", short(a))
				return
			}
			who = append(who, a)
		}
	}
	if b.run.settings != nil && !b.run.settings.Get().MasterPlays {
		filtered := make([]common.Address, 0, len(who))
		for _, a := range who {
			if a != master.Address {
				filtered = append(filtered, a)
			}
		}
		who = filtered
	}
	unique := make([]common.Address, 0, len(who))
	seen := map[common.Address]bool{}
	for _, a := range who {
		if !seen[a] {
			unique = append(unique, a)
			seen[a] = true
		}
	}
	who = unique
	if len(who) == 0 {
		b.st.Logf("bad", "没有参赛账号")
		return
	}

	together := p.EntryMode == "together"
	checks := make([]*Seat, 0, len(who))
	for _, a := range who {
		checks = append(checks, &Seat{Address: a})
	}
	verified, err := b.run.chain.VerifyDelegation(ctx, checks, sq.Impl(), nil)
	if err != nil {
		b.st.Logf("bad", "读取委托状态失败：%v", err)
		return
	}
	usable := make([]common.Address, 0, len(who))
	for _, a := range who {
		if !verified[a] {
			if together {
				b.st.Logf("bad", "%s 委托未确认，等齐模式未发送交易", short(a))
				return
			}
			b.st.Logf("warn", "%s 委托未确认，跳过", short(a))
			continue
		}
		usable = append(usable, a)
	}
	who = usable
	if len(who) == 0 {
		b.st.Logf("bad", "没有已确认委托的参赛账号")
		return
	}
	if err := sq.requireDelegated(ctx, master.Address); err != nil {
		b.st.Logf("bad", "%v", err)
		return
	}
	current, err := sq.arenaProgress(ctx, arena, who, true)
	if err != nil {
		b.st.Logf("bad", "读取场次失败：%v", err)
		return
	}
	day := current.Day
	goals := map[common.Address]uint64{}
	for _, a := range who {
		goals[a] = min(current.Players[a].Matches+uint64(p.Rounds), uint64(MaxMatchesPerDay))
	}
	mode := "能打就打"
	if together {
		mode = "等齐再打"
	}
	b.st.Logf("ok", "开跑：%d 个号，每号再打最多 %d 场，%s；跨组账号按实际 Gas 合并处理", len(who), p.Rounds, mode)
	txs := 0
	simFails := 0
	var waitSince time.Time
	lastWait := ""
	for ctx.Err() == nil {
		b.run.ks.Touch()
		if current.Day != day {
			b.st.Logf("warn", "已跨游戏日，请按新一天场次重新开跑")
			return
		}
		eligible, remaining, reason := readyPlayers(current, who, goals, p.Rounds == 1 && !together)
		completed := p.Rounds
		for _, a := range who {
			left := max(0, int(goals[a])-int(current.Players[a].Matches))
			completed = min(completed, p.Rounds-left)
		}
		b.set(func(pr *Progress) { pr.Round = completed })
		if remaining == 0 {
			b.st.Logf("ok", "本次完成：确认 %d 笔入场交易；收益保留，需收款时手动归集", txs)
			return
		}
		if len(eligible) == 0 || (together && len(eligible) < remaining) {
			if p.Rounds == 1 && !together {
				b.set(func(pr *Progress) {
					pr.Round = 1
					pr.Skipped = remaining
					pr.Reason = fmt.Sprintf("本次处理结束，%d 个账号仍在局内或等待条件，不等待补打", remaining)
				})
				b.st.Logf("ok", "本次结束：%d 笔交易，%d 个账号跳过，不等待补打", txs, remaining)
				return
			}
			if waitSince.IsZero() {
				waitSince = time.Now()
			}
			if time.Since(waitSince) >= 20*time.Minute {
				b.set(func(pr *Progress) { pr.Reason = "等待入场条件超过 20 分钟，本次结束：" + reason })
				b.st.Logf("warn", "%s", b.st.Snapshot().Batch.Reason)
				return
			}
			status := fmt.Sprintf("%s：%d/%d 已就绪；%s", mode, len(eligible), remaining, reason)
			if status != lastWait {
				b.set(func(pr *Progress) { pr.Step = status })
				b.st.Logf("", "%s", status)
				lastWait = status
			}
			next, err := b.awaitArenaChange(ctx, sq, arena, who, current, time.Until(waitSince.Add(20*time.Minute)), !*fastPlay)
			if err != nil {
				b.set(func(pr *Progress) { pr.Reason = fmt.Sprintf("等待结束：%v", err) })
				b.st.Logf("warn", "%v", err)
				return
			}
			current = next
			continue
		}
		waitSince = time.Time{}
		lastWait = ""
		b.set(func(pr *Progress) {
			pr.Step = fmt.Sprintf("整批模拟 %d 个账号及 Gas", len(eligible))
			pr.Reason = ""
		})
		preview, err := b.preparePlay(ctx, sq, eligible, current.Block, together)
		if err != nil {
			simFails++
			b.set(func(pr *Progress) {
				pr.Reason = fmt.Sprintf("第 %d 次模拟未通过，自动重试中：%v", simFails, err)
			})
			b.st.Logf("warn", "模拟未通过（第 %d 次），不发送交易，等下一局自动重试：%v", simFails, err)
			if simFails >= 6 {
				b.set(func(pr *Progress) { pr.Reason = "连续 6 次模拟未通过，已停止：" + err.Error() })
				b.st.Logf("bad", "连续 6 次模拟未通过，停止：%v", err)
				return
			}
			time.Sleep(time.Duration(min(simFails, 3)) * 5 * time.Second)
			if next, werr := b.awaitArenaChange(ctx, sq, arena, who, current, 10*time.Minute, !*fastPlay); werr == nil {
				current = next
			} else {
				b.st.Logf("warn", "等待下一局失败：%v", werr)
				time.Sleep(10 * time.Second)
			}
			continue
		}
		simFails = 0
		b.st.Logf("", "整批模拟（区块 %d）：%d/%d 个可入场，主号实际补币 %s fLGNS，Gas 上限 %d", preview.Block, len(preview.Who), len(eligible), fmtUnits(preview.Funded), preview.Gas)
		b.set(func(pr *Progress) { pr.Step = fmt.Sprintf("第 %d 笔 · %d 个号入场", txs+1, len(preview.Who)) })
		var rec *types.Receipt
		gas := preview.Gas
		for attempt := 1; attempt <= 4; attempt++ {
			preview.Gas = gas
			rec, err = sq.sendPlay(ctx, master, preview)
			if err != nil {
				b.st.Logf("warn", "入场交易第 %d 次发送失败：%v（自动对账后重试）", attempt, err)
				if attempt == 4 {
					break
				}
				time.Sleep(time.Duration(attempt) * 3 * time.Second)
				_ = b.run.chain.RecoverPending(ctx)
				if p2, perr := b.preparePlay(ctx, sq, eligible, current.Block, together); perr == nil {
					preview = p2
					if p2.Gas > gas {
						gas = p2.Gas
					}
				}
				continue
			}
			if rec.Status == types.ReceiptStatusSuccessful {
				break
			}
			// 回滚：如果 gas 基本用满，判定为 gas 不足，翻倍后重发
			if rec.GasUsed+rec.GasUsed/50 >= gas && gas < 60_000_000 {
				next := gas * 2
				if next > 60_000_000 {
					next = 60_000_000
				}
				b.st.Logf("warn", "入场交易回滚（疑似 gas 不足：used %d / limit %d），提高到 %d 重试", rec.GasUsed, gas, next)
				gas = next
				err = nil
				time.Sleep(2 * time.Second)
				_ = b.run.chain.RecoverPending(ctx)
				continue
			}
			err = fmt.Errorf("入场交易被回滚：%s", rec.TxHash.Hex())
			break
		}
		if err == nil && rec != nil && rec.Status != types.ReceiptStatusSuccessful {
			err = fmt.Errorf("入场交易被回滚：%s", rec.TxHash.Hex())
		}
		if err != nil {
			b.set(func(pr *Progress) { pr.Reason = "入场交易失败：" + err.Error() })
			b.st.Logf("bad", "入场未完成，已停止：%v", err)
			return
		}
		txs++
		got, err := enteredPlayers(rec, arena, preview.Who)
		if err != nil {
			b.st.Logf("bad", "%v", err)
			return
		}
		b.set(func(pr *Progress) { pr.Entered += len(got) })
		b.st.Logf("ok", "第 %d 笔：确认 %d/%d 个号入场（gas %d）", txs, len(got), len(preview.Who), rec.GasUsed)
		if len(got) != len(preview.Who) {
			b.set(func(pr *Progress) {
				pr.Reason = fmt.Sprintf("本笔上链 %d/%d 入场，剩余账号下一轮继续", len(got), len(preview.Who))
			})
			b.st.Logf("warn", "%s", b.st.Snapshot().Batch.Reason)
		}
		var confirmed []uint64
		if rec.BlockNumber != nil {
			confirmed = []uint64{rec.BlockNumber.Uint64()}
		}
		current, err = sq.arenaProgress(ctx, arena, who, !*fastPlay, confirmed...)
		if err != nil {
			b.st.Logf("bad", "交易已确认，但读取最新场次失败：%v", err)
			return
		}
	}
	b.st.Logf("warn", "已停止，已发送交易已等待回执")
}

func (b *Batch) HarvestNow(who []common.Address) error {
	if err := b.run.ks.requireLocalAccounts(who); err != nil {
		return err
	}
	if _, _, err := b.run.ready(); err != nil {
		return err
	}
	b.mu.Lock()
	if b.prog.Running {
		b.mu.Unlock()
		return fmt.Errorf("正在打，等它跑完或者按停止")
	}
	if !b.st.TryBusy("批量运行") {
		b.mu.Unlock()
		return fmt.Errorf("有其他操作正在进行")
	}
	ctx, cancel := context.WithCancel(context.Background())
	b.cancel = cancel
	b.prog = Progress{Running: true, Step: "收集"}
	b.mu.Unlock()

	go func() {
		defer cancel()
		defer b.finish()
		var herr error
		for attempt := 1; attempt <= 4; attempt++ {
			herr = b.harvest(ctx, who)
			if herr == nil {
				break
			}
			msg := strings.ToLower(herr.Error())
			if !(strings.Contains(msg, "429") || strings.Contains(msg, "rate limit") || strings.Contains(msg, "too many requests")) {
				break
			}
			b.st.Logf("warn", "归集遇到 RPC 限流（429），30 秒后重试（第 %d 次）", attempt)
			select {
			case <-ctx.Done():
			case <-time.After(30 * time.Second):
			}
			if ctx.Err() != nil {
				break
			}
		}
		if err := herr; err != nil {
			b.st.Logf("bad", "收集未完成：%v", err)
			b.set(func(pr *Progress) { pr.Running = false; pr.Step = "收集未完成" })
			return
		}
		b.set(func(pr *Progress) {
			pr.Running = false
			pr.Step = "收完"
		})
		b.mu.Lock()
		b.cancel = nil
		b.mu.Unlock()
	}()
	return nil
}

func (b *Batch) harvest(ctx context.Context, who []common.Address) error {
	if err := b.run.ks.requireLocalAccounts(who); err != nil {
		return err
	}
	sq, master, err := b.run.ready()
	if err != nil {
		b.st.Logf("bad", "%v", err)
		return err
	}
	total := new(big.Int)
	defer func() {
		b.set(func(pr *Progress) { pr.Harvested = fmtUnits(total) })
	}()
	pending := who
	for pass := 1; pass <= 5; pass++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		b.run.ks.Touch()
		before, berr := sq.Overview(ctx)
		var groupErr error
		batchNo := 0
		for limit := gatherGroupSize; len(pending) > 0; {
			batchNo++
			if groupErr = ctx.Err(); groupErr != nil {
				break
			}
			planned := min(limit, len(pending))
			n, rec, err := sq.sendHarvestPrefix(ctx, master, pending[:planned], nil)
			if err != nil {
				groupErr = err
				break
			}
			if n < planned {
				b.st.Logf("", "收集 Gas 预估超限，本批已从 %d 个地址拆到 %d 个", planned, n)
			}
			group := pending[:n]
			pending, limit = pending[n:], n
			b.st.Logf("ok", "fLGNS 第 %d 趟第 %d 批，%d 个地址（gas %d）", pass, batchNo, len(group), rec.GasUsed)
			if groupErr = sq.HarvestJiaziPages(ctx, master, group); groupErr != nil {
				break
			}
		}
		after, aerr := sq.Overview(ctx)
		if berr == nil && aerr == nil && after.MasterWei.Cmp(before.MasterWei) > 0 {
			total.Add(total, new(big.Int).Sub(after.MasterWei, before.MasterWei))
		}
		if groupErr != nil {
			return fmt.Errorf("收集第 %d 趟第 %d 批失败：%w", pass, batchNo, groupErr)
		}
		b.st.Logf("ok", "收集第 %d 趟完成：累计进主号 %s", pass, fmtUnits(total))

		rctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		refreshErr := b.run.refresh(rctx, refreshBalancesOnly)
		cancel()
		if refreshErr != nil {
			return fmt.Errorf("交易已上链，但无法确认是否收干净：%w", refreshErr)
		}
		var left *big.Int
		pending, left, err = remainingHarvest(who, b.st.Snapshot().Rows)
		if err != nil {
			return err
		}
		if len(pending) == 0 {
			b.st.Logf("ok", "收干净了，全部进主号")
			return nil
		}
		if pass == 5 {
			break
		}
		b.st.Logf("", "还剩 %d 个账号可收 %s，下一趟只补收这些账号", len(pending), fmtUnits(left))
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(3 * time.Second):
		}
	}
	return fmt.Errorf("收了 5 趟还有剩，请等结算后继续收集")
}

func remainingHarvest(selected []common.Address, rows []*Pulse) ([]common.Address, *big.Int, error) {
	ready := make(map[common.Address]*big.Int, len(rows))
	for _, row := range rows {
		ready[row.Who] = row.Ready
	}
	var pending []common.Address
	total := new(big.Int)
	for _, addr := range selected {
		amount := ready[addr]
		if amount == nil {
			return nil, nil, fmt.Errorf("缺少 %s 的刷新余额，无法确认是否收干净", short(addr))
		}
		if amount.Sign() > 0 {
			pending = append(pending, addr)
			total.Add(total, amount)
		}
	}
	return pending, total, nil
}

func (b *Batch) finish() {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := b.run.Refresh(ctx); err != nil {
		b.st.Logf("warn", "余额刷新失败，页面保留上次快照：%v", err)
	}
	if rows := b.st.Snapshot().Rows; len(rows) > 0 {
		groupDir := filepath.Dir(b.run.ks.Path())
		if groupDir != "" {
			// 表格放在 data 同级目录（程序根目录），一组一份
			rootDir := filepath.Dir(filepath.Dir(groupDir))
			group := filepath.Base(groupDir)
			// 当日收入按官网规则算（不再用"转账流水 + 扣整百"）：
			//   彩头    0.8 × (当日场次 − 当日夺冠)
			//   师承    0.4 × 当日场次
			//   甲子俸  200/60 × 当日推进笔数
			//   敬师礼  0.25 × 弟子当日有效席位（只有师父有）
			sq, masterSeat, rerr := b.run.ready()
			if rerr != nil {
				b.st.Logf("bad", "读合约失败，本次不写收益表：%v", rerr)
				b.st.Idle()
				return
			}
			adv := map[common.Address]int{}
			for _, r := range rows {
				if r == nil {
					continue
				}
				n, jerr := sq.jiaziAdvanceDays(ctx, r.Who)
				if jerr != nil {
					b.st.Logf("warn", "读 %s 的甲子俸推进数失败（按 0 算）：%v", short(r.Who), jerr)
					continue
				}
				adv[r.Who] = n
			}
			// 师父的敬师礼：门下弟子当日有效席位合计（每弟子封顶 12）
			seats := 0
			for _, r := range rows {
				if r == nil || r.Who == masterSeat.Address {
					continue
				}
				seats += min(int(r.MatchesToday), 12)
			}
			rewards := map[common.Address]*rewardInfo{}
			for _, r := range rows {
				if r == nil {
					continue
				}
				m := int(r.MatchesToday)
				won := 0
				if r.TodayWins != nil {
					won = int(*r.TodayWins)
				}
				if won > m {
					won = m
				}
				caitou := 0.8 * float64(max(0, m-won))
				shicheng := 0.4 * float64(m)
				jiazi := (200.0 / 60.0) * float64(adv[r.Who])
				jingshi := 0.0
				if r.Who == masterSeat.Address {
					jingshi = 0.25 * float64(seats)
				}
				income := caitou + shicheng + jiazi + jingshi
				info := &rewardInfo{
					Total: new(big.Int), Champ: uint64(won),
					Caitou: caitou, Shicheng: shicheng, Jiazi: jiazi, Jingshi: jingshi,
				}
				info.Total.SetString(strconv.FormatFloat(income*1e18, 'f', 0, 64), 10)
				rewards[r.Who] = info
			}
			master := masterSeat.Address
			cfg := b.run.Config()
			masterBal := new(big.Int)
			bctx, bcancel := context.WithTimeout(context.Background(), 20*time.Second)
			if v, berr := b.run.chain.tokenBalance(bctx, cfg.Token, master); berr == nil && v != nil {
				masterBal = v
			} else if berr != nil {
				b.st.Logf("warn", "读取主号余额失败：%v", berr)
			}
			bcancel()
			var werr error
			for attempt := 1; attempt <= 3; attempt++ {
				werr = appendRunStats(rootDir, group, rows, rewards, master, masterBal)
				if werr == nil {
					break
				}
				b.st.Logf("warn", "写收益表第 %d 次失败：%v", attempt, werr)
				time.Sleep(800 * time.Millisecond)
			}
			if werr != nil {
				b.st.Logf("warn", "写收益表失败：%v", werr)
			} else {
				b.st.Logf("ok", "已追加到 %s", filepath.Join(rootDir, "收益记录-"+group+".xlsx"))
				refreshMasterBalances(context.Background(), b.run.chain, rootDir)
				if err := rebuildStatsFiles(rootDir); err != nil {
					b.st.Logf("warn", "重建总表失败：%v", err)
				}
			}
		}
	}
	b.st.Idle()
}
