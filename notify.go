package main

import (
	"fmt"
)

// notifyf 带日志的通知：失败不影响主流程。
func (s *Server) notifyf(format string, args ...any) {
	text := fmt.Sprintf(format, args...)
	s.st.Logf("ok", "通知：%s", text)
	msg := "TangBot " + Mainnet.Label + "\n" + text
	go notifyTelegramFromEnv(msg)
	go notifyDeBoxFromEnv(msg)
}
