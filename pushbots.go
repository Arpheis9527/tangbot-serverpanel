package main

// 机器人推送：DeBox / Telegram。用于服务器定时任务通知和面板里的“测试推送”。

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

var spPushHTTP = &http.Client{Timeout: 20 * time.Second}

func notifyTelegramSend(token, chat, text string) error {
	token = strings.TrimSpace(token)
	chat = strings.TrimSpace(chat)
	if token == "" || chat == "" {
		return fmt.Errorf("Telegram Token 或 Chat ID 为空")
	}
	body, _ := json.Marshal(map[string]any{
		"chat_id":                  chat,
		"text":                     text,
		"disable_web_page_preview": true,
	})
	url := fmt.Sprintf("https://api.telegram.org/bot%s/sendMessage", token)
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := spPushHTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("Telegram HTTP %d", resp.StatusCode)
	}
	var r struct {
		OK          bool   `json:"ok"`
		Description string `json:"description"`
	}
	_ = json.Unmarshal(respBody, &r)
	if !r.OK {
		if r.Description != "" {
			return fmt.Errorf("Telegram：%s", r.Description)
		}
		return fmt.Errorf("Telegram 返回失败")
	}
	return nil
}

func notifyDeBoxSend(appKey, chatID, chatType, text string) error {
	appKey = strings.TrimSpace(appKey)
	chatID = strings.TrimSpace(chatID)
	chatType = strings.ToLower(strings.TrimSpace(chatType))
	if chatType == "" {
		chatType = "private"
	}
	if appKey == "" || chatID == "" {
		return fmt.Errorf("DeBox App Key 或 Chat ID 为空")
	}
	body, _ := json.Marshal(map[string]string{
		"chat_id":    chatID,
		"chat_type":  chatType,
		"content":    text,
		"parse_mode": "richtext",
	})
	req, err := http.NewRequest(http.MethodPost, "https://open.debox.pro/openapi/bot/sendMessage", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-KEY", appKey)
	resp, err := spPushHTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	var r struct {
		OK      bool   `json:"ok"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(respBody, &r)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("DeBox HTTP %d", resp.StatusCode)
	}
	if !r.OK {
		if r.Message != "" {
			return fmt.Errorf("DeBox：%s", r.Message)
		}
		return fmt.Errorf("DeBox 返回失败")
	}
	return nil
}

func notifyTelegramFromEnv(text string) {
	if err := notifyTelegramSend(os.Getenv("TANGBOT_TG_TOKEN"), os.Getenv("TANGBOT_TG_CHAT"), text); err != nil {
		return
	}
}

func notifyDeBoxFromEnv(text string) {
	if err := notifyDeBoxSend(
		os.Getenv("TANGBOT_DEBOX_APP_KEY"),
		os.Getenv("TANGBOT_DEBOX_CHAT_ID"),
		os.Getenv("TANGBOT_DEBOX_CHAT_TYPE"),
		text,
	); err != nil {
		return
	}
}
