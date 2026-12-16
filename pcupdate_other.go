//go:build !windows && !darwin

package main

import "fmt"

func canSelfUpdate() bool { return false }

func checkPlatformUpdate() (*updateInfo, error) {
	return nil, fmt.Errorf("当前平台没有应用内更新，请直接用新程序替换")
}

func applyPlatformUpdate() error {
	return fmt.Errorf("请下载新程序覆盖")
}

// maybeCheckPCUpdate 该平台没有启动自动更新。
func maybeCheckPCUpdate() {}
