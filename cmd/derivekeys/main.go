// 离线批量派生私钥：按助记词派生，输出 CSV 和可直接导入 TangBot 的私钥列表。
// 不含任何网络代码，可断网运行。
//
// 助记词文件一行一个，支持两种格式：
//
//	助记词
//	标签|助记词|起始序号|数量
package main

import (
	"bufio"
	"encoding/csv"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum/crypto"
	"github.com/tyler-smith/go-bip32"
	"github.com/tyler-smith/go-bip39"
)

func pause() {
	fmt.Print("\n按回车退出…")
	_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
}

func deriveKey(mnemonic, path string) (string, string, error) {
	if !bip39.IsMnemonicValid(mnemonic) {
		return "", "", fmt.Errorf("助记词校验不过（单词或顺序不对）")
	}
	seed := bip39.NewSeed(mnemonic, "")
	master, err := bip32.NewMasterKey(seed)
	if err != nil {
		return "", "", err
	}
	cur := master
	for _, part := range strings.Split(strings.TrimPrefix(path, "m/"), "/") {
		var idx uint32
		hardened := strings.HasSuffix(part, "'")
		part = strings.TrimSuffix(part, "'")
		if _, err := fmt.Sscanf(part, "%d", &idx); err != nil {
			return "", "", fmt.Errorf("路径无效: %s", path)
		}
		if hardened {
			idx += bip32.FirstHardenedChild
		}
		cur, err = cur.NewChildKey(idx)
		if err != nil {
			return "", "", err
		}
	}
	priv, err := crypto.ToECDSA(cur.Key)
	if err != nil {
		return "", "", err
	}
	addr := crypto.PubkeyToAddress(priv.PublicKey).Hex()
	keyHex := fmt.Sprintf("%x", crypto.FromECDSA(priv))
	return addr, keyHex, nil
}

type job struct {
	label    string
	mnemonic string
	start    int
	count    int
}

func loadJobs(path string) ([]job, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var jobs []job
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1024), 1024*1024)
	n := 0
	for sc.Scan() {
		line := strings.TrimSpace(strings.TrimPrefix(sc.Text(), "\ufeff"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		n++
		parts := strings.Split(line, "|")
		j := job{start: 0, count: 1}
		if len(parts) == 1 {
			j.label = fmt.Sprintf("第%d条", n)
			j.mnemonic = strings.Join(strings.Fields(parts[0]), " ")
		} else {
			j.label = strings.TrimSpace(parts[0])
			j.mnemonic = strings.Join(strings.Fields(parts[1]), " ")
			if len(parts) > 2 {
				if _, err := fmt.Sscanf(strings.TrimSpace(parts[2]), "%d", &j.start); err != nil {
					return nil, fmt.Errorf("第 %d 行起始序号无效：%s", n, parts[2])
				}
			}
			if len(parts) > 3 {
				if _, err := fmt.Sscanf(strings.TrimSpace(parts[3]), "%d", &j.count); err != nil {
					return nil, fmt.Errorf("第 %d 行数量无效：%s", n, parts[3])
				}
			}
		}
		if j.label == "" {
			j.label = fmt.Sprintf("第%d条", n)
		}
		if j.count <= 0 || j.count > 1000 {
			return nil, fmt.Errorf("第 %d 行数量需在 1~1000", n)
		}
		jobs = append(jobs, j)
	}
	return jobs, sc.Err()
}

func safeName(s string) string {
	r := strings.NewReplacer("/", "_", "\\", "_", ":", "_", "*", "_", "?", "_", "\"", "_", "<", "_", ">", "_", "|", "_")
	return strings.TrimSpace(r.Replace(s))
}

func main() {
	file := flag.String("file", "", "助记词文件：一行一个")
	mnemonic := flag.String("mnemonic", "", "直接传一个助记词（不推荐）")
	per := flag.Int("per", 1, "未使用标签格式时，每个助记词派生几个号")
	start := flag.Int("start", 0, "未使用标签格式时的起始序号")
	outDir := flag.String("out", "", "输出目录，默认程序所在目录")
	args := os.Args[1:]
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		drag := args[0]
		os.Args = append([]string{os.Args[0]}, args[1:]...)
		*file = drag
	}
	flag.Parse()

	var jobs []job
	if *file != "" {
		var err error
		jobs, err = loadJobs(*file)
		if err != nil {
			fmt.Println("读助记词文件失败：", err)
			pause()
			os.Exit(1)
		}
	}
	if strings.TrimSpace(*mnemonic) != "" {
		jobs = append(jobs, job{label: "单个", mnemonic: strings.Join(strings.Fields(*mnemonic), " "), start: *start, count: *per})
	}
	if len(jobs) == 0 {
		fmt.Println("没有读到助记词。")
		fmt.Println("把助记词文件拖到 exe 上即可，文件格式：")
		fmt.Println("  标签|助记词|起始序号|数量")
		fmt.Println("  组A主号|word ... word|0|1")
		fmt.Println("  组A小号|word ... word|0|23")
		pause()
		os.Exit(1)
	}
	if *outDir == "" {
		exe, err := os.Executable()
		if err == nil {
			*outDir = filepath.Dir(exe)
		} else {
			*outDir, _ = os.Getwd()
		}
	}
	if err := os.MkdirAll(*outDir, 0o755); err != nil {
		fmt.Println("创建输出目录失败：", err)
		pause()
		os.Exit(1)
	}

	stamp := time.Now().Format("20060102-150405")
	csvPath := filepath.Join(*outDir, "tangbot-keys-"+stamp+".csv")
	cf, err := os.Create(csvPath)
	if err != nil {
		fmt.Println("创建 CSV 失败：", err)
		pause()
		os.Exit(1)
	}
	w := csv.NewWriter(cf)
	_ = w.Write([]string{"group", "account_no", "path", "address", "private_key"})

	imports := map[string]*os.File{}
	total, bad := 0, 0
	for _, j := range jobs {
		if !bip39.IsMnemonicValid(j.mnemonic) {
			fmt.Printf("[%s] 助记词无效，已跳过\n", j.label)
			bad++
			continue
		}
		f, ok := imports[j.label]
		if !ok {
			f, err = os.Create(filepath.Join(*outDir, "import-"+safeName(j.label)+".txt"))
			if err != nil {
				fmt.Println("创建文件失败：", err)
				pause()
				os.Exit(1)
			}
			imports[j.label] = f
		}
		fmt.Printf("[%s]\n", j.label)
		for i := j.start; i < j.start+j.count; i++ {
			path := fmt.Sprintf("m/44'/60'/0'/0/%d", i)
			addr, key, err := deriveKey(j.mnemonic, path)
			if err != nil {
				fmt.Printf("  序号 %d 派生失败：%v\n", i, err)
				bad++
				break
			}
			_ = w.Write([]string{j.label, fmt.Sprint(i), path, addr, key})
			fmt.Fprintln(f, key)
			total++
			fmt.Printf("  %02d  %s\n", i, addr)
		}
	}
	w.Flush()
	cf.Close()
	for _, f := range imports {
		f.Close()
	}

	fmt.Println()
	if total == 0 {
		fmt.Println("没有生成任何账号，请检查文件格式和助记词。")
		_ = os.Remove(csvPath)
		pause()
		os.Exit(1)
	}
	fmt.Printf("共 %d 个账号，跳过 %d 条无效助记词\n", total, bad)
	fmt.Println("输出目录：", *outDir)
	fmt.Println("  CSV（含地址/路径/私钥）：", filepath.Base(csvPath))
	fmt.Print("  导入文件：")
	first := true
	for label := range imports {
		if !first {
			fmt.Print("、")
		}
		fmt.Print("import-" + safeName(label) + ".txt")
		first = false
	}
	fmt.Println()
	fmt.Println()
	fmt.Println("安全提醒：文件含明文私钥，导入完成后请删除；本程序不联网。")
	_ = exec.Command("explorer.exe", *outDir).Start()
	pause()
}
