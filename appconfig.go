package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

const defaultGroupName = "默认"

// dataRoot 返回本面板的数据根目录：优先 exe 同级的 data-serverpanel，
// 不可写时退回本面板自己的用户配置目录。不会与本地 TangBot 共用 data/。
func dataRoot() string {
	if dir := filepath.Join(programDir(), panelDataDirName); ensureDir(dir) == nil {
		return dir
	}
	if dir := userConfigRoot(); dir != "" && ensureDir(dir) == nil {
		return dir
	}
	return filepath.Join(programDir(), panelDataDirName)
}

func ensureDir(dir string) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	st, err := os.Stat(dir)
	if err != nil {
		return err
	}
	if !st.IsDir() {
		return fmt.Errorf("%s 不是目录", dir)
	}
	return nil
}

// userConfigRoot 是本面板的用户数据目录（仅作为程序目录不可写时的兜底）。
func userConfigRoot() string {
	home, _ := os.UserHomeDir()
	switch runtime.GOOS {
	case "windows":
		if d := strings.TrimSpace(os.Getenv("APPDATA")); d != "" {
			return filepath.Join(d, panelAppID)
		}
		if home != "" {
			return filepath.Join(home, "AppData", "Roaming", panelAppID)
		}
	case "darwin":
		if home != "" {
			return filepath.Join(home, "Library", "Application Support", panelAppID)
		}
	default:
		if d := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); d != "" {
			return filepath.Join(d, panelAppID)
		}
		if home != "" {
			return filepath.Join(home, ".config", panelAppID)
		}
	}
	return ""
}

// programDir 返回程序真正所在的目录（go run 时退回当前目录）。
func programDir() string {
	cwd, err := os.Getwd()
	if err != nil {
		cwd = "."
	}
	exe, err := os.Executable()
	if err != nil {
		return cwd
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	return systemRoot(exe, cwd)
}

func sanitizeGroup(name string) string {
	name = strings.TrimSpace(name)
	name = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f { // 控制字符（含 Tab/换行/NUL）一律换成下划线
			return '_'
		}
		switch r {
		case '\\', '/', ':', '*', '?', '"', '<', '>', '|':
			return '_'
		}
		return r
	}, name)
	name = strings.Trim(name, " .")
	if name == "" {
		return defaultGroupName
	}
	if r := []rune(name); len(r) > 40 {
		name = string(r[:40])
	}
	return name
}

// groupVaultPath 是某个账号组下密钥文件的路径。
func groupVaultPath(root, group string) string {
	return filepath.Join(root, sanitizeGroup(group), "keys.json")
}

// listGroups 列出 data 下所有已经导入过账号的组（含 keys.json 的目录）。
func listGroups(root string) []string {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if _, err := os.Stat(filepath.Join(root, e.Name(), "keys.json")); err == nil {
			out = append(out, e.Name())
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i] == defaultGroupName {
			return true
		}
		if out[j] == defaultGroupName {
			return false
		}
		return out[i] < out[j]
	})
	return out
}

// firstGroup 返回启动时默认进入的组：优先"默认"，否则排序后的第一个。
func firstGroup(root string) string {
	if groups := listGroups(root); len(groups) > 0 {
		return groups[0]
	}
	return defaultGroupName
}

// defaultKeyfile 返回启动时使用的密钥路径。
func defaultKeyfile() string {
	root := dataRoot()
	return groupVaultPath(root, firstGroup(root))
}

// webviewDataDir 给 WebView2 的缓存单独开目录，跟组放在一起。
func webviewDataDir(vault string) string {
	return filepath.Join(filepath.Dir(vault), "webview2")
}

// autoLoginPath 是"记住密码"文件的位置，和密钥同目录。
func autoLoginPath(vault string) string {
	return filepath.Join(filepath.Dir(vault), ".autologin")
}

// migrateLegacy 保留给统一启动流程调用。独立服务器面板不导入本地 TangBot 的
// 账号/密钥目录，避免两个程序共用私钥库。
func migrateLegacy(root string) error {
	_ = root
	return nil
}
