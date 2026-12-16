//go:build windows

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"time"
	"unsafe"
)

const pcUpdateManifest = "https://raw.githubusercontent.com/" + panelUpdateRepo + "/main/update/pc-version.json"

type pcManifest struct {
	VersionCode int            `json:"versionCode"`
	VersionName string         `json:"versionName"`
	URL         string         `json:"url"`
	SHA256      string         `json:"sha256"`
	Notes       string         `json:"notes"`
	Changes     []updateChange `json:"changes"`
}

var (
	user32      = syscall.NewLazyDLL("user32.dll")
	procMsgBox  = user32.NewProc("MessageBoxW")
	MB_YESNO    = uintptr(0x00000004)
	MB_ICONINFO = uintptr(0x00000040)
	MB_ICONWARN = uintptr(0x00000030)
	IDYES       = 6
)

func msgBox(title, text string, flags uintptr) int {
	t, _ := syscall.UTF16PtrFromString(title)
	m, _ := syscall.UTF16PtrFromString(text)
	r, _, _ := procMsgBox.Call(0, uintptr(unsafe.Pointer(m)), uintptr(unsafe.Pointer(t)), flags)
	return int(r)
}

// canSelfUpdate Windows 可以在应用内下载并替换程序。
func canSelfUpdate() bool { return true }

// checkPlatformUpdate 拉取 PC 版清单，和当前 versionCode 比对。
func checkPlatformUpdate() (*updateInfo, error) {
	m, err := fetchPCManiifest()
	if err != nil {
		return nil, err
	}
	return &updateInfo{
		Platform:   "windows",
		Current:    appVersion,
		Latest:     "v" + trimV(m.VersionName),
		LatestCode: m.VersionCode,
		URL:        m.URL,
		Notes:      m.Notes,
		Changes:    m.Changes,
		HasUpdate:  m.VersionCode > versionCode,
		CanInstall: true,
	}, nil
}

// applyPlatformUpdate 下载并校验新程序，然后启动替换脚本。
// 调用方要在返回页面之后再退出进程，替换脚本会等当前进程结束。
func applyPlatformUpdate() error {
	m, err := fetchPCManiifest()
	if err != nil {
		return err
	}
	if m.VersionCode <= versionCode {
		return fmt.Errorf("已经是最新版本（%s）", appVersion)
	}
	if m.URL == "" {
		return fmt.Errorf("更新清单里没有下载地址")
	}
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("找不到当前程序路径：%w", err)
	}
	tmp := filepath.Join(os.TempDir(), "TangBotServerPanel-update-"+m.VersionName+".exe")
	if err := downloadAndVerify(m.URL, m.SHA256, tmp); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("下载或校验失败：%w", err)
	}
	if err := startPCUpdate(tmp, exe); err != nil {
		return fmt.Errorf("无法启动安装进程：%w", err)
	}
	return nil
}

// maybeCheckPCUpdate 启动后静默检查一次：有新版只记一条提示，
// 不再弹阻塞式对话框——更新入口在页面的「版本与更新」里，
// 那里能看到更新公告和带进度的下载条。
func maybeCheckPCUpdate() {
	if os.Getenv("TANGBOT_SERVERPANEL_NO_UPDATE") == "1" {
		return
	}
	time.Sleep(3 * time.Second)
	info, err := checkPlatformUpdate()
	if err != nil || info == nil || !info.HasUpdate || info.URL == "" {
		return
	}
	updateState.mu.Lock()
	updateState.v.Stage = "发现新版本 " + info.Latest + "，可在页面点「下载更新」"
	updateState.mu.Unlock()
}
func fetchPCManiifest() (*pcManifest, error) {
	c := &http.Client{Timeout: 10 * time.Second}
	resp, err := c.Get(pcUpdateManifest)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var m pcManifest
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&m); err != nil {
		return nil, err
	}
	return &m, nil
}

func downloadAndVerify(url, want, dst string) error {
	c := &http.Client{Timeout: 10 * time.Minute}
	// 先探测大小和是否支持 Range；支持就 8 路并发下载，单连接慢时能明显加速
	size, ranges := probeDownload(c, url)
	updateProgressBegin("下载更新", size)
	var finalErr error
	defer func() { updateProgressEnd(finalErr) }()
	if size > 4<<20 && ranges {
		if err := parallelDownload(c, url, dst, size, 8); err == nil {
			updateProgressStage("校验文件")
			finalErr = verifyDownloaded(dst, want)
			return finalErr
		}
		// 并发失败就退回单连接
		_ = os.Remove(dst)
		updateProgressBegin("下载更新（单连接）", size)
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
	if size <= 0 && resp.ContentLength > 0 {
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
	if want != "" && !equalFold(got, want) {
		finalErr = fmt.Errorf("sha256 不一致：got %s want %s", got, want)
		return finalErr
	}
	return nil
}
func verifyDownloaded(dst, want string) error {
	f, err := os.Open(dst)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	got := hex.EncodeToString(h.Sum(nil))
	if want != "" && !equalFold(got, want) {
		return fmt.Errorf("sha256 不一致：got %s want %s", got, want)
	}
	return nil
}

func equalFold(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := 0; i < len(a); i++ {
		ca, cb := a[i], b[i]
		if 'A' <= ca && ca <= 'Z' {
			ca += 'a' - 'A'
		}
		if 'A' <= cb && cb <= 'Z' {
			cb += 'a' - 'A'
		}
		if ca != cb {
			return false
		}
	}
	return true
}

// startPCUpdate 写一个等待退出→替换→重启的批处理，并脱离当前进程启动。
// updateScriptPath 挑一个真正可写的目录放替换脚本。
// 之前固定用 os.TempDir()，有些机器 TEMP 目录被安全软件拦住，
// 会出现 "open ...tangbot-update-xxx.cmd: Access is denied"。
func updateScriptPath(name string) (string, error) {
	candidates := make([]string, 0, 3)
	if dir := os.Getenv("LOCALAPPDATA"); dir != "" {
		candidates = append(candidates, filepath.Join(dir, "TangBotServerPanel"))
	}
	if exe, err := os.Executable(); err == nil {
		candidates = append(candidates, filepath.Dir(exe))
	}
	candidates = append(candidates, os.TempDir())
	var lastErr error
	for _, dir := range candidates {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			lastErr = err
			continue
		}
		p := filepath.Join(dir, name)
		f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
		if err != nil {
			lastErr = err
			continue
		}
		f.Close()
		_ = os.Remove(p)
		return p, nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("没有可写目录")
	}
	return "", lastErr
}

func startPCUpdate(newExe, target string) error {
	script, err := updateScriptPath(fmt.Sprintf("tangbot-serverpanel-update-%d.cmd", os.Getpid()))
	if err != nil {
		return fmt.Errorf("找不到可写目录放更新脚本：%w", err)
	}
	body := "@echo off\r\n" +
		"setlocal\r\n" +
		":wait\r\n" +
		"tasklist /FI \"PID eq %~1\" /NH 2>nul | find \"%~1\" >nul\r\n" +
		"if not errorlevel 1 (\r\n" +
		"  timeout /t 1 /nobreak >nul\r\n" +
		"  goto wait\r\n" +
		")\r\n" +
		"copy /y \"%~2\" \"%~3\" >nul\r\n" +
		"start \"\" \"%~3\"\r\n" +
		"del /f /q \"%~2\" >nul 2>nul\r\n" +
		"(goto) 2>nul & del \"%~f0\"\r\n"
	if err := os.WriteFile(script, []byte(body), 0o644); err != nil {
		return err
	}
	cmd := exec.Command("cmd.exe", "/c", script, strconv.Itoa(os.Getpid()), newExe, target)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x00000008 | 0x00000200}
	return cmd.Start()
}
