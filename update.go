package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

// updateInfo 是「检查更新」统一返回给页面的结构，各平台用同一套字段。
type updateInfo struct {
	Platform   string `json:"platform"`
	Current    string `json:"current"`
	Latest     string `json:"latest"`
	LatestCode int    `json:"latestCode"`
	URL        string `json:"url"`
	Notes      string `json:"notes"`
	// Changes 是本次更新的公告条目（新增/优化/修复），清单里有就显示，
	// 没有就退回只显示 Notes。
	Changes   []updateChange `json:"changes,omitempty"`
	HasUpdate bool           `json:"hasUpdate"`
	// CanInstall=true 表示能在应用内下载并替换（Windows/macOS）；
	// false 表示只能打开下载链接（安卓 APK、其它平台）。
	CanInstall bool `json:"canInstall"`
}

// fetchManifest 拉一份更新清单，带超时和大小上限。
func fetchManifest(url string, dst any) error {
	c := &http.Client{Timeout: 15 * time.Second}
	resp, err := c.Get(url)
	if err != nil {
		return fmt.Errorf("连不上更新服务器：%w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("更新清单 HTTP %d", resp.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(dst); err != nil {
		return fmt.Errorf("更新清单格式不对：%w", err)
	}
	return nil
}

// trimV 去掉版本号前面的 v，清单里存的是 "1.50" 这种形式。
func trimV(s string) string {
	if len(s) > 0 && (s[0] == 'v' || s[0] == 'V') {
		return s[1:]
	}
	return s
}
