// 测试环境启动器：起本地 fork -> 造币 -> 启动 TangBot（测试模式）。
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

type fundEntry struct {
	Addr string `json:"addr"`
	F    string `json:"f"`
	G    string `json:"g"`
}

func rpc(url, method string, params []any) (json.RawMessage, error) {
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	cl := &http.Client{Timeout: 20 * time.Second}
	resp, err := cl.Post(url, "application/json", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var out struct {
		Result json.RawMessage `json:"result"`
		Error  any             `json:"error"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	if out.Error != nil {
		return nil, fmt.Errorf("%v", out.Error)
	}
	return out.Result, nil
}

func waitChain(url string) bool {
	for i := 0; i < 150; i++ {
		if _, err := rpc(url, "eth_chainId", []any{}); err == nil {
			return true
		}
		time.Sleep(time.Second)
	}
	return false
}

func main() {
	kit := flag.String("kit", "", "测试环境目录（默认用程序所在目录）")
	headless := flag.Bool("headless", false, "只起后端，不开窗口")
	flag.Parse()

	kitAbs := *kit
	if kitAbs == "" {
		if exe, err := os.Executable(); err == nil {
			kitAbs = filepath.Dir(exe)
		}
	}
	kitAbs, _ = filepath.Abs(kitAbs)
	// 测试数据放在测试环境目录下（AppData 在受限环境下可能写不进去）
	dataDir := filepath.Join(kitAbs, "运行数据")
	vault := filepath.Join(dataDir, "data", "default", "keys.json")
	logDir := filepath.Join(dataDir, "logs")
	fmt.Println("数据目录:", dataDir)
	if err := os.MkdirAll(filepath.Dir(vault), 0o755); err != nil {
		fmt.Println("建数据目录失败:", err)
	}
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		fmt.Println("建日志目录失败:", err)
	}
	applyACL(dataDir)

	if _, err := os.Stat(vault); err != nil {
		if err := copyFile(filepath.Join(kitAbs, "data", "default", "keys.json"), vault); err != nil {
			fmt.Println("复制测试 vault 失败:", err)
		}
		if err := copyFile(filepath.Join(kitAbs, "data", "default", "keys.json.settings.json"), vault+".settings.json"); err != nil {
			fmt.Println("复制测试配置失败:", err)
		}
	}

	const url = "http://127.0.0.1:8545"
	const chainVersion = "v2-blocktime"
	marker := filepath.Join(dataDir, "chain.version")
	up := false
	if _, err := rpc(url, "eth_chainId", []any{}); err == nil {
		up = true
		if b, err := os.ReadFile(marker); err != nil || strings.TrimSpace(string(b)) != chainVersion {
			fmt.Println("检测到旧版测试链，重启中...")
			kill := exec.Command("taskkill", "/IM", "anvil.exe", "/F")
			kill.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
			_ = kill.Run()
			time.Sleep(2 * time.Second)
			up = false
		}
	}
	if !up {
		fmt.Println("启动本地测试链（fork 主网，首次约 20-60 秒）...")
		anvil := filepath.Join(kitAbs, "anvil.exe")
		cmd := exec.Command(anvil,
			"--fork-url", "https://rpc3.anubispace.org",
			"--chain-id", "6714",
			"--host", "127.0.0.1", "--port", "8545",
			"--gas-limit", "100000000", "--code-size-limit", "50000",
			"--block-time", "1",
			"--accounts", "10", "--balance", "1000000")
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x00000008}
		if f, err := os.Create(filepath.Join(logDir, "anvil.log")); err == nil {
			cmd.Stdout = f
			cmd.Stderr = f
		}
		if err := cmd.Start(); err != nil {
			fmt.Println("启动 anvil 失败:", err)
			os.Exit(1)
		}
		_ = cmd.Process.Release()
		up = waitChain(url)
		if up {
			_ = os.WriteFile(marker, []byte(chainVersion), 0o644)
		}
	}
	if !up {
		fmt.Println("测试链启动失败，看", filepath.Join(logDir, "anvil.log"))
		os.Exit(1)
	}

	raw, err := os.ReadFile(filepath.Join(kitAbs, "fund.json"))
	if err != nil {
		fmt.Println("读 fund.json 失败:", err)
		os.Exit(1)
	}
	var fund []fundEntry
	if err := json.Unmarshal(raw, &fund); err != nil {
		fmt.Println("解析 fund.json 失败:", err)
		os.Exit(1)
	}
	huge := "0x" + pad64(hugeHex())
	gas := "0x" + bigHex(1000)
	fmt.Printf("给 %d 个测试号充值...\n", len(fund))
	for _, f := range fund {
		_, _ = rpc(url, "anvil_setBalance", []any{f.Addr, gas})
		_, _ = rpc(url, "anvil_setStorageAt", []any{"0xffFfBe730E2CdE54D8928D36F547e41DEb66Aaaa", f.F, huge})
		_, _ = rpc(url, "anvil_setStorageAt", []any{"0x83fd06F0846d9D90B3016bF670Efe2E0B11cDe14", f.G, huge})
	}
	fmt.Println("充值完成：每人 1000 gas + 1 万亿 fLGNS/DAI")

	// 主号拜师：fork 上用 impersonate 直接发交易，省得手动签
	if len(fund) > 0 {
		ensureMasterBound(url, fund[0].Addr)
	}

	root := filepath.Dir(kitAbs)
	// 测试环境自动解锁，避免每次输密码
	pwFile := filepath.Join(dataDir, "testpass.txt")
	_ = os.WriteFile(pwFile, []byte("testpass123"), 0o600)
	args := []string{"-keys", vault, "-rpc", url, "-rpc-only", "-idle-lock", "0", "-password-file", pwFile}
	if *headless {
		cli := filepath.Join(root, "Windows", "备用工具", "tangbot-cli.exe")
		cmd := exec.Command(cli, append([]string{"-no-open", "-addr", "127.0.0.1:19300"}, args...)...)
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x00000008}
		cmd.Stdout = mustCreate(filepath.Join(logDir, "tangbot.log"))
		cmd.Stderr = mustCreate(filepath.Join(logDir, "tangbot.err"))
		if err := cmd.Start(); err != nil {
			fmt.Println("启动失败:", err)
			os.Exit(1)
		}
		_ = cmd.Process.Release()
		time.Sleep(3 * time.Second)
		fmt.Println("测试后端已启动：http://127.0.0.1:19300")
		return
	}
	gui := filepath.Join(root, "Windows", "TangBot.exe")
	cmd := exec.Command(gui, args...)
	if err := cmd.Start(); err != nil {
		fmt.Println("启动失败:", err)
		os.Exit(1)
	}
	fmt.Println("TangBot 已用【测试链】打开。解锁密码 testpass123。")
	fmt.Println("第一次：设置页点「一键创建合约」，师父地址已预填。")
}

// ensureMasterBound 让测试主号先"拜师"，这样它才能当别人的师父、部署合约。
func ensureMasterBound(url, master string) {
	const lineage = "0xB84B4ADf44DDa95fceA681A91Ea78dAD341DB395"
	const shifu = "0xaDC9F3926a184Ce96Bf09F9390390d9e45793771"

	arg := "0" + strings.Repeat("0", 23) + strings.ToLower(master[2:])
	res, err := rpc(url, "eth_call", []any{map[string]any{"to": lineage, "data": "0x3fd98363" + arg}, "latest"})
	if err != nil {
		fmt.Println("查询师承失败:", err)
		return
	}
	var hexRes string
	if err := json.Unmarshal(res, &hexRes); err != nil {
		return
	}
	if len(hexRes) > 2 && strings.Trim(hexRes[2:], "0") != "" {
		return // 已经有师父
	}

	_, _ = rpc(url, "anvil_impersonateAccount", []any{master})
	tx := map[string]any{
		"from": master,
		"to":   lineage,
		"data": "0x81bac14f" + "0" + strings.Repeat("0", 23) + strings.ToLower(shifu[2:]),
		"gas":  "0x7a120",
	}
	if _, err := rpc(url, "eth_sendTransaction", []any{tx}); err != nil {
		fmt.Println("主号拜师失败:", err)
	} else {
		fmt.Println("主号已在测试链上拜师")
	}
	_, _ = rpc(url, "anvil_stopImpersonatingAccount", []any{master})
}

// applyACL 把测试数据目录收紧成"仅当前用户"，TangBot 才肯把它当密钥目录。
func applyACL(dir string) {
	user := os.Getenv("USERNAME")
	if user == "" {
		return
	}
	c := exec.Command("icacls", dir, "/inheritance:r", "/grant:r", user+":(OI)(CI)F")
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	_ = c.Run()
}

func mustCreate(p string) *os.File {
	f, err := os.Create(p)
	if err != nil {
		return nil
	}
	return f
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("读 %s: %w", src, err)
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return fmt.Errorf("写 %s: %w", dst, err)
	}
	defer out.Close()
	if _, err := io.Copy(out, in); err != nil {
		return err
	}
	return out.Sync()
}

func bigHex(n int64) string {
	// 1000 * 10^18
	x := "3635c9adc5dea00000"
	return x
}

func hugeHex() string { return "c9f2c9cd04674edea40000000" }

func pad64(s string) string {
	for len(s) < 64 {
		s = "0" + s
	}
	return s
}
