package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// runFixPending 命令行版"撤回卡住的交易"：先等撤回交易上链，
// 如果原交易是部署合约，再自动重新部署一份并更新设置文件。返回进程退出码。
func runFixPending(ctx context.Context, chain *Chain, ks *Keystore, keyfile string) int {
	chain.journalPath = ks.Path() + ".pending.json"
	logPath := filepath.Join(filepath.Dir(ks.Path()), "fix-pending.log")
	var lf *os.File
	if f, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600); err == nil {
		lf = f
		defer lf.Close()
	}
	logf := func(format string, a ...any) {
		msg := fmt.Sprintf(format, a...)
		fmt.Println(msg)
		if lf != nil {
			_, _ = fmt.Fprintf(lf, "%s %s\n", time.Now().Format("2006-01-02 15:04:05"), msg)
		}
	}
	logf("=== fix-pending 开始 ===")
	logf("密钥文件：%s", ks.Path())

	master := ks.Master()
	if master == nil {
		logf("❌ 密钥库里没有主号，先执行 TangBot.exe -add master")
		return 1
	}
	p, err := chain.pending()
	if err != nil {
		logf("❌ 读待确认记录失败：%v", err)
		return 1
	}
	if p == nil || p.Resolved {
		logf("当前没有卡住的待确认交易。")
		return 0
	}
	logf("待确认交易：%s（nonce %d，部署合约=%v）", p.Hash.Hex(), p.Nonce, p.IsCreate())
	logf("1/2 发撤回交易（同一 nonce、更高 gas）…")
	cancelHash, price, err := chain.CancelPending(ctx, master)
	if err != nil {
		logf("❌ 撤回失败：%v", err)
		logf("   常见原因：RPC 节点拒绝、主号 DAI 不足（撤回约需 0.01 DAI）")
		return 1
	}
	logf("   已发出：%s（%s gwei）", cancelHash.Hex(), formatUnits(price, 9))
	logf("   等待上链（最多 3 分钟）…")
	rec, err := chain.WaitReceipt(ctx, cancelHash)
	if err != nil {
		logf("⚠️ 撤回交易还没确认：%v", err)
		logf("   等 1~2 分钟后重新运行本命令即可继续。")
		return 1
	}
	if rec.Status == 0 {
		logf("⚠️ 撤回交易回滚（nonce 已消耗），继续尝试重新部署。")
	} else {
		logf("✅ 撤回已确认，原交易作废。")
	}
	if !p.IsCreate() {
		logf("原交易不是部署交易，已按“只撤回”处理。需要部署请打开面板点“一键创建合约”。")
		return 0
	}

	// 上级固定为本组主号；主号未绑上级只提示，不代绑。
	shifu := master.Address
	if err := ensureMasterUpline(ctx, chain, master.Address); err != nil {
		logf("❌ %v", err)
		return 1
	}
	logf("2/2 重新部署合约（上级 %s）…", shifu.Hex())
	addr, err := DeploySquad(ctx, chain, master, Mainnet, shifu)
	if err != nil {
		logf("❌ 重新部署失败：%v", err)
		logf("   常见原因：主号 DAI 余额不足（部署约需少量 DAI）")
		return 1
	}
	logf("✅ 新合约：%s", addr.Hex())
	settingsPath := ks.Path() + ".settings.json"
	if settings, serr := LoadSettings(settingsPath, chain.chainID); serr == nil && settings != nil {
		_ = settings.Update(func(v *Settings) {
			v.ChainID = chain.chainID
			v.Arena = Mainnet.Arena.Hex()
			v.Master, v.Contract = master.Address.Hex(), addr.Hex()
			v.Shifu = shifu.Hex()
		})
	}
	logf("打开 TangBot，会自动载入新合约；继续做 委托 / 入册 / 绑定上级+授权。")
	return 0
}

// runForceDeploy 忽略"上一笔交易待确认"的拦截，直接用链上已确认的 nonce 重新部署：
// 内存池里的旧交易会被这一笔（更高 gas）替换掉，不用先单独发撤回交易。
func runForceDeploy(ctx context.Context, chain *Chain, ks *Keystore, keyfile string) int {
	chain.journalPath = ks.Path() + ".pending.json"
	logPath := filepath.Join(filepath.Dir(ks.Path()), "fix-pending.log")
	var lf *os.File
	if f, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600); err == nil {
		lf = f
		defer lf.Close()
	}
	logf := func(format string, a ...any) {
		msg := fmt.Sprintf(format, a...)
		fmt.Println(msg)
		if lf != nil {
			_, _ = fmt.Fprintf(lf, "%s %s\n", time.Now().Format("2006-01-02 15:04:05"), msg)
		}
	}
	logf("=== force-deploy 开始 ===")
	logf("密钥文件：%s", ks.Path())

	master := ks.Master()
	if master == nil {
		logf("❌ 密钥库里没有主号")
		return 1
	}
	if !GameReady() {
		logf("❌ %s", gameNotReadyMessage())
		return 1
	}
	if _, err := os.Stat(chain.journalPath); err == nil {
		bak := chain.journalPath + ".bak-" + time.Now().Format("20060102-150405")
		if err := os.Rename(chain.journalPath, bak); err != nil {
			logf("❌ 无法移走旧的待确认记录：%v", err)
			return 1
		}
		logf("已把旧的待确认记录移到 %s（不再拦截新交易）", filepath.Base(bak))
	} else {
		logf("没有旧的待确认记录，直接部署。")
	}

	nonce, err := chain.LatestNonce(ctx, master.Address)
	if err != nil {
		logf("❌ 读链上 nonce 失败：%v", err)
		return 1
	}
	logf("使用 nonce %d 重新部署（链上已确认的 nonce；同 nonce 的旧交易会被替换）", nonce)

	shifu := master.Address
	if err := ensureMasterUpline(ctx, chain, master.Address); err != nil {
		logf("❌ %v", err)
		return 1
	}
	logf("开始部署（上级 %s）…", shifu.Hex())
	addr, err := DeploySquadAt(ctx, chain, master, Mainnet, shifu, nonce)
	if err != nil {
		logf("❌ 部署失败：%v", err)
		return 1
	}
	logf("✅ 新合约：%s", addr.Hex())
	settingsPath := ks.Path() + ".settings.json"
	if settings, serr := LoadSettings(settingsPath, chain.chainID); serr == nil && settings != nil {
		_ = settings.Update(func(v *Settings) {
			v.ChainID = chain.chainID
			v.Arena = Mainnet.Arena.Hex()
			v.Master, v.Contract = master.Address.Hex(), addr.Hex()
			v.Shifu = shifu.Hex()
		})
	}
	logf("打开 TangBot，会自动载入新合约；继续做 委托 / 入册 / 绑定上级+授权。")
	return 0
}
