//go:build darwin

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const macUpdateManifest = "https://raw.githubusercontent.com/" + panelUpdateRepo + "/main/update/mac-version.json"

type macAsset struct {
	URL    string `json:"url"`
	SHA256 string `json:"sha256"`
}

type macManifest struct {
	VersionCode int            `json:"versionCode"`
	VersionName string         `json:"versionName"`
	Notes       string         `json:"notes"`
	Changes     []updateChange `json:"changes"`
	Intel       macAsset       `json:"intel"`
	Arm         macAsset       `json:"arm"`
}

// canSelfUpdate macOS 可以在应用内下载并替换程序。
func canSelfUpdate() bool { return true }

// checkPlatformUpdate 拉取 macOS 清单，和当前 versionCode 比对。
func checkPlatformUpdate() (*updateInfo, error) {
	m, err := fetchMacManifest()
	if err != nil {
		return nil, err
	}
	asset := m.Intel
	if runtime.GOARCH == "arm64" {
		asset = m.Arm
	}
	return &updateInfo{
		Platform:   "darwin",
		Current:    appVersion,
		Latest:     "v" + trimV(m.VersionName),
		LatestCode: m.VersionCode,
		URL:        asset.URL,
		Notes:      m.Notes,
		Changes:    m.Changes,
		HasUpdate:  m.VersionCode > versionCode,
		CanInstall: true,
	}, nil
}

// applyPlatformUpdate 下载 → 校验 → 替换当前程序，并挂一个 2 秒后重启的脚本。
// 调用方返回页面后再退出，重启脚本会等旧进程让出端口。
func applyPlatformUpdate() error {
	m, err := fetchMacManifest()
	if err != nil {
		return err
	}
	if m.VersionCode <= versionCode {
		return fmt.Errorf("已经是最新版本（%s）", appVersion)
	}
	asset := m.Intel
	if runtime.GOARCH == "arm64" {
		asset = m.Arm
	}
	if asset.URL == "" || asset.SHA256 == "" {
		return fmt.Errorf("更新清单里没有当前芯片的下载地址")
	}
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("找不到当前程序路径：%w", err)
	}
	tmp := filepath.Join(os.TempDir(), fmt.Sprintf("tangbot-serverpanel-mac-%d", m.VersionCode))
	if err := downloadMac(asset.URL, asset.SHA256, tmp); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("下载或校验失败：%w", err)
	}
	old := exe + ".old"
	_ = os.Remove(old)
	if err := os.Rename(exe, old); err != nil {
		return fmt.Errorf("替换失败：%w", err)
	}
	if err := copyFile(tmp, exe); err != nil {
		_ = os.Rename(old, exe)
		return fmt.Errorf("写入失败：%w", err)
	}
	_ = os.Chmod(exe, 0o755)
	_ = os.Remove(tmp)
	_ = os.Remove(old)
	if err := relaunchMac(exe); err != nil {
		return fmt.Errorf("无法重启新版本：%w", err)
	}
	return nil
}

// relaunchMac 写一个延迟重启脚本，脱离当前进程执行。
func relaunchMac(exe string) error {
	var b strings.Builder
	b.WriteString("#!/bin/sh\nsleep 2\nexec ")
	for _, a := range os.Args {
		b.WriteString("'")
		b.WriteString(strings.ReplaceAll(a, "'", `'\''`))
		b.WriteString("' ")
	}
	b.WriteString("\n")
	p := filepath.Join(os.TempDir(), "tangbot-serverpanel-relaunch.sh")
	if err := os.WriteFile(p, []byte(b.String()), 0o755); err != nil {
		return err
	}
	return exec.Command("/bin/sh", p).Start()
}

// maybeCheckPCUpdate 在 macOS 上同样检查更新：询问 → 下载 → 校验 → 替换并重启。
func maybeCheckPCUpdate() {
	time.Sleep(6 * time.Second)
	info, err := checkPlatformUpdate()
	if err != nil || !info.HasUpdate {
		return
	}
	log.Printf("发现 macOS 新版本 %s", info.Latest)
	if !macConfirm(fmt.Sprintf("TangBot 服务器面板 新版本 %s 已发布。\n\n%s\n\n现在下载并重启更新吗？", info.Latest, info.Notes)) {
		return
	}
	if err := applyPlatformUpdate(); err != nil {
		log.Printf("macOS 更新失败：%v", err)
		return
	}
	os.Exit(0)
}

func fetchMacManifest() (*macManifest, error) {
	c := &http.Client{Timeout: 15 * time.Second}
	resp, err := c.Get(macUpdateManifest)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var m macManifest
	if err := json.NewDecoder(resp.Body).Decode(&m); err != nil {
		return nil, err
	}
	return &m, nil
}

func downloadMac(url, want, dst string) error {
	c := &http.Client{Timeout: 10 * time.Minute}
	// 先探大小：进度条要总大小才好看
	var total int64
	if req, err := http.NewRequest(http.MethodHead, url, nil); err == nil {
		if resp, err := c.Do(req); err == nil {
			total = resp.ContentLength
			resp.Body.Close()
		}
	}
	updateProgressBegin("下载更新", total)
	var finalErr error
	defer func() { updateProgressEnd(finalErr) }()

	// 支持 Range 且文件够大就走 8 路并发，速度能翻几倍
	if size, ranges := probeDownload(c, url); size > 4<<20 && ranges {
		if perr := parallelDownload(c, url, dst, size, 8); perr == nil {
			updateProgressStage("校验文件")
			got := ""
			if b, rerr := os.ReadFile(dst); rerr == nil {
				sum := sha256.Sum256(b)
				got = hex.EncodeToString(sum[:])
			}
			if !strings.EqualFold(got, want) {
				finalErr = fmt.Errorf("sha256 不一致：got %s want %s", got, want)
				return finalErr
			}
			return nil
		}
		_ = os.Remove(dst)
		updateProgressBegin("下载更新（单连接）", total)
	}

	resp, err := c.Get(url)
	if err != nil {
		finalErr = err
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		finalErr = fmt.Errorf("HTTP %d", resp.StatusCode)
		return finalErr
	}
	if total <= 0 && resp.ContentLength > 0 {
		updateProgressSetTotal(resp.ContentLength)
	}
	f, err := os.Create(dst)
	if err != nil {
		finalErr = err
		return err
	}
	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(f, h), progressReader{r: resp.Body}); err != nil {
		f.Close()
		finalErr = err
		return err
	}
	if err := f.Close(); err != nil {
		finalErr = err
		return err
	}
	updateProgressStage("校验文件")
	got := hex.EncodeToString(h.Sum(nil))
	if !strings.EqualFold(got, want) {
		finalErr = fmt.Errorf("sha256 不一致：got %s want %s", got, want)
		return finalErr
	}
	return nil
}
func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := dst + ".new"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}

func macConfirm(text string) bool {
	script := fmt.Sprintf(`display dialog %q buttons {"稍后", "现在更新"} default button "现在更新" with title "TangBot 服务器面板 更新"`, text)
	out, err := exec.Command("osascript", "-e", script).Output()
	if err != nil {
		return false
	}
	return strings.Contains(string(out), "现在更新")
}
