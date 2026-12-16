package main

// 服务器操作面板：通过 SSH 安装/更新 TangBot 服务、上传账号组、解锁口令、游戏配置和机器人配置。
// 账号解锁口令只在内存中做校验，然后传到远端独立目录，不写入本地配置。

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

type spDeployReq struct {
	ServerID       string `json:"serverId"`
	Password       string `json:"password,omitempty"`       // 服务器 SSH 密码（临时或已记住）
	UnlockPassword string `json:"unlockPassword,omitempty"` // 账号库解锁口令；只在本次请求/内存中
}

type spStep struct {
	Name string `json:"name"`
	OK   bool   `json:"ok"`
	Out  string `json:"out,omitempty"`
}

type spRemoteGroup struct {
	Local  string
	Remote string
}

func spEffectiveServerPassword(profile *SPServer, transient string) string {
	if transient != "" {
		return transient
	}
	if profile != nil {
		return profile.Password
	}
	return ""
}

func spBuildRemoteGroups(groups []string, primary string) ([]spRemoteGroup, error) {
	if len(groups) == 0 {
		return nil, nil
	}
	if primary == "" {
		primary = spPickPrimaryGroup(groups)
	}
	if primary == "" {
		return nil, fmt.Errorf("没有选择主账号组")
	}
	// 本地有 main 组时优先作为主组；这样 remote 的 main 不会和另一个组冲突。
	for _, g := range groups {
		if sanitizeGroup(g) == "main" {
			primary = g
			break
		}
	}
	if primary == "" {
		return nil, fmt.Errorf("没有选择主账号组")
	}
	var out []spRemoteGroup
	used := map[string]string{}
	for _, g := range groups {
		remote := sanitizeGroup(g)
		if g == primary {
			remote = "main"
		}
		if remote == "" || remote == "." || remote == ".." || strings.ContainsAny(remote, `/\`) {
			return nil, fmt.Errorf("账号组「%s」的服务器组名不合法", g)
		}
		if remote == "main" && g != primary {
			return nil, fmt.Errorf("账号组「%s」和主账号组都会映射到 main，请在本地改组名", g)
		}
		if prev, ok := used[remote]; ok {
			return nil, fmt.Errorf("账号组「%s」和「%s」映射到相同的服务器组名「%s」", prev, g, remote)
		}
		used[remote] = g
		out = append(out, spRemoteGroup{Local: g, Remote: remote})
	}
	return out, nil
}

func spEnvLine(key, val string) string {
	val = strings.TrimSpace(val)
	val = strings.NewReplacer("\r", "", "\n", "").Replace(val)
	if val == "" {
		return ""
	}
	esc := strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(val)
	return key + `="` + esc + `"` + "\n"
}

func spBotEnv(cfg SPBotConfig) string {
	var b strings.Builder
	b.WriteString("# TangBot 推送配置（由 TangBot 服务器面板生成）\n")
	if v := spEnvLine("TANGBOT_TG_TOKEN", cfg.Telegram.Token); v != "" {
		b.WriteString(v)
	}
	if v := spEnvLine("TANGBOT_TG_CHAT", cfg.Telegram.ChatID); v != "" {
		b.WriteString(v)
	}
	if v := spEnvLine("TANGBOT_DEBOX_APP_KEY", cfg.DeBox.AppKey); v != "" {
		b.WriteString(v)
	}
	if v := spEnvLine("TANGBOT_DEBOX_CHAT_ID", cfg.DeBox.ChatID); v != "" {
		b.WriteString(v)
	}
	// DeBox 通知固定走私聊：避免误发到群聊。
	if v := spEnvLine("TANGBOT_DEBOX_CHAT_TYPE", "private"); v != "" {
		b.WriteString(v)
	}
	return b.String()
}

// spDeployServer 执行一次完整部署；日志通过 log 实时回调。密码不会写入日志。
func (s *Server) spDeployServer(req spDeployReq, log func(string)) ([]spStep, error) {
	var steps []spStep
	add := func(name string, ok bool, out string) {
		steps = append(steps, spStep{Name: name, OK: ok, Out: out})
		if log != nil {
			status := "OK"
			if !ok {
				status = "FAIL"
			}
			msg := fmt.Sprintf("[%s] %s", status, name)
			if strings.TrimSpace(out) != "" {
				msg += "：" + strings.TrimSpace(out)
			}
			log(msg)
		}
	}

	cfg, err := spLoadConfig()
	if err != nil {
		return steps, err
	}
	profile, _ := spFindServer(cfg, strings.TrimSpace(req.ServerID))
	if profile == nil {
		return steps, fmt.Errorf("找不到服务器配置，请先保存配置")
	}
	root := spGroupRoot(s, cfg)
	groups, err := spValidateGroupsUnderRoot(root, profile.Groups)
	if err != nil {
		return steps, err
	}
	primary := profile.PrimaryGroup
	if primary == "" {
		primary = spPickPrimaryGroup(groups)
	}
	for _, g := range groups {
		if sanitizeGroup(g) == "main" {
			primary = g
			break
		}
	}
	remoteGroups, err := spBuildRemoteGroups(groups, primary)
	if err != nil {
		return steps, err
	}

	// 先在本地验证解锁口令；验证不通过就不动服务器。
	if len(groups) > 0 {
		if req.UnlockPassword == "" {
			return steps, fmt.Errorf("请填写账号解锁密码")
		}
		if log != nil {
			log(fmt.Sprintf("验证账号组解锁密码（%d 组）…", len(groups)))
		}
		for _, g := range groups {
			if err := spVerifyGroupPassword(root, g, req.UnlockPassword); err != nil {
				return steps, fmt.Errorf("账号组「%s」解锁失败：密码不正确或密钥文件损坏", g)
			}
		}
		add("解锁验证", true, fmt.Sprintf("%d 个账号组", len(groups)))
	}

	keyPath, pubKey, err := spEnsureDeployKey()
	if err != nil {
		return steps, err
	}
	serverPw := spEffectiveServerPassword(profile, req.Password)
	target := spSSHTarget{Host: profile.Host, User: profile.User, Password: serverPw, KeyPath: keyPath}
	client, err := target.dial()
	if err != nil {
		return steps, fmt.Errorf("SSH 连接失败：%w（如果本机公钥尚未安装到服务器，请在下面填写服务器密码）", err)
	}
	if serverPw != "" {
		// 安装公钥；登录用户需要有 ~/.ssh/authorized_keys 的写权限。
		cmd := `mkdir -p ~/.ssh && chmod 700 ~/.ssh && touch ~/.ssh/authorized_keys && chmod 600 ~/.ssh/authorized_keys && ` +
			`(grep -qxF ` + spShellQuote(pubKey) + ` ~/.ssh/authorized_keys || echo ` + spShellQuote(pubKey) + ` >> ~/.ssh/authorized_keys)`
		if out, err := spRun(client, cmd); err != nil {
			client.Close()
			return steps, fmt.Errorf("安装本机公钥失败：%v %s", err, strings.TrimSpace(out))
		}
		client.Close()
		keyTarget := spSSHTarget{Host: profile.Host, User: profile.User, KeyPath: keyPath}
		keyClient, kerr := keyTarget.dial()
		if kerr != nil {
			return steps, fmt.Errorf("公钥已写入，但用公钥登录验证失败：%w", kerr)
		}
		client = keyClient
		add("SSH 连接与公钥", true, fmt.Sprintf("%s@%s", profile.User, profile.Host))
	} else {
		add("SSH 连接", true, fmt.Sprintf("%s@%s（本机公钥）", profile.User, profile.Host))
	}
	defer client.Close()

	// 记住旧服务是否在运行；部署中途失败时尽量把服务拉回来，避免留在停服状态。
	activeBefore, _ := spRun(client, "systemctl is-active tangbot.service 2>/dev/null || true")
	wasActive := strings.TrimSpace(activeBefore) == "active"
	stoppedByUs := false
	serviceUp := false
	defer func() {
		if stoppedByUs && !serviceUp {
			if log != nil {
				log("部署中断，尝试重新启动原来的 TangBot 服务…")
			}
			_, _ = spRun(client, "systemctl start tangbot.service >/dev/null 2>&1")
		}
	}()

	// 本地服务器程序
	binPath, err := spResolveServerBinary(log)
	if err != nil {
		return steps, err
	}
	binData, err := os.ReadFile(binPath)
	if err != nil {
		return steps, err
	}
	if !spIsELFAmd64(binData) {
		return steps, fmt.Errorf("服务器程序不是 Linux amd64 ELF：%s", binPath)
	}
	sum := sha256.Sum256(binData)
	add("服务器程序", true, fmt.Sprintf("%s（%d 字节，sha256 %s…）", filepath.Base(binPath), len(binData), hex.EncodeToString(sum[:])[:12]))

	// 上传新二进制到 /tmp
	if err := spUploadFile(client, "/tmp/tangbot-panel-new", binData, "0755", "root:root"); err != nil {
		return steps, err
	}
	if log != nil {
		log("服务器程序已上传，准备安装目录与服务…")
	}
	if wasActive {
		if out, err := spRun(client, "systemctl stop tangbot.service"); err != nil {
			return steps, fmt.Errorf("停止旧服务失败：%v %s", err, strings.TrimSpace(out))
		}
		stoppedByUs = true
		add("停止旧服务", true, "已停止，正在更新")
	}

	// 目录、用户、备份、安装二进制
	var setup strings.Builder
	setup.WriteString("set -e\n")
	setup.WriteString("if ! getent group tangbot >/dev/null; then groupadd --system tangbot; fi\n")
	setup.WriteString("if ! id -u tangbot >/dev/null 2>&1; then useradd --system --gid tangbot --home-dir /opt/tangbot --shell /usr/sbin/nologin tangbot; fi\n")
	setup.WriteString("install -d -m 0755 -o tangbot -g tangbot /opt/tangbot\n")
	setup.WriteString("install -d -m 0755 -o tangbot -g tangbot /opt/tangbot/data\n")
	setup.WriteString("install -d -m 0700 -o tangbot -g tangbot /opt/tangbot/secrets\n")
	setup.WriteString("install -d -m 0700 -o tangbot -g tangbot /opt/tangbot/data/main\n")
	// 旧版部署工具曾把口令文件放在账号组目录里；新版本统一放到 /opt/tangbot/secrets。
	setup.WriteString("rm -f /opt/tangbot/data/main/.secret\n")
	// 备份将要覆盖的服务器账号组目录，避免本地覆盖掉服务器上更新的密钥/状态。
	ts := time.Now().Format("20060102-150405")
	backupDir := "/opt/tangbot/backups/" + ts
	if len(remoteGroups) > 0 {
		setup.WriteString("install -d -m 0700 -o root -g root " + spShellQuote(backupDir) + "\n")
		for _, rg := range remoteGroups {
			dir := "/opt/tangbot/data/" + rg.Remote
			setup.WriteString("if [ -d " + spShellQuote(dir) + " ]; then cp -a " + spShellQuote(dir) + " " + spShellQuote(backupDir+"/") + "; fi\n")
		}
	}
	// 其余账号组目录
	for _, rg := range remoteGroups {
		if rg.Remote == "main" {
			continue
		}
		setup.WriteString("install -d -m 0700 -o tangbot -g tangbot " + spShellQuote("/opt/tangbot/data/"+rg.Remote) + "\n")
	}
	setup.WriteString("if [ -f /opt/tangbot/tangbot ]; then cp -p /opt/tangbot/tangbot /opt/tangbot/tangbot.bak." + ts + "; fi\n")
	setup.WriteString("install -o root -g root -m 0755 /tmp/tangbot-panel-new /opt/tangbot/tangbot\n")
	setup.WriteString("rm -f /tmp/tangbot-panel-new\n")
	if out, err := spRun(client, setup.String()); err != nil {
		return steps, fmt.Errorf("初始化服务器目录/安装程序失败：%v %s", err, strings.TrimSpace(out))
	}
	add("安装目录与程序", true, "/opt/tangbot")

	// 校验远端二进制
	if out, err := spRun(client, "sha256sum /opt/tangbot/tangbot"); err != nil {
		return steps, fmt.Errorf("校验服务器程序失败：%v", err)
	} else if !strings.HasPrefix(strings.TrimSpace(out), hex.EncodeToString(sum[:])) {
		return steps, fmt.Errorf("服务器程序校验值不一致")
	}

	// 上传账号组文件（主组映射到 main；其他组保留服务器组名）
	uploadedGroups := 0
	for _, rg := range remoteGroups {
		localDir := filepath.Join(root, rg.Local)
		// 注意：服务器是 Linux，远端路径必须用 path.Join（正斜杠），
		// 不能用 filepath.Join；在 Windows 上运行程序时后者会生成反斜杠路径。
		remoteDir := path.Join("/opt/tangbot/data", rg.Remote)
		names := []string{"keys.json", "keys.json.settings.json", "play-only.json"}
		uploaded := 0
		for _, name := range names {
			raw, rerr := os.ReadFile(filepath.Join(localDir, name))
			if rerr != nil {
				if os.IsNotExist(rerr) {
					continue
				}
				return steps, fmt.Errorf("读取本地账号组文件 %s/%s 失败：%w", rg.Local, name, rerr)
			}
			if err := spUploadFile(client, path.Join(remoteDir, name), raw, "0600", "tangbot:tangbot"); err != nil {
				return steps, err
			}
			uploaded++
		}
		if uploaded == 0 {
			return steps, fmt.Errorf("账号组「%s」没有可上传的 keys.json", rg.Local)
		}
		uploadedGroups++
		if log != nil {
			log(fmt.Sprintf("上传账号组：%s → 服务器 %s", rg.Local, rg.Remote))
		}
	}
	if uploadedGroups > 0 {
		add("上传账号组", true, fmt.Sprintf("%d 个组，服务器主组为 main", uploadedGroups))
	}

	// 解锁口令：在本地验证通过后写入服务器独立目录，不放进账号组目录。
	if len(groups) > 0 {
		if err := spUploadFile(client, "/opt/tangbot/secrets/unlock.secret", []byte(req.UnlockPassword), "0600", "tangbot:tangbot"); err != nil {
			return steps, err
		}
		add("上传解锁口令", true, "/opt/tangbot/secrets/unlock.secret（与账号组目录分离）")
	} else {
		// 本次没有选择账号组：清掉旧的解锁口令，避免留下一个没有对应账号组的口令文件。
		if _, err := spRun(client, "rm -f /opt/tangbot/secrets/unlock.secret"); err != nil {
			return steps, fmt.Errorf("清理旧解锁口令失败：%v", err)
		}
		add("清理解锁口令", true, "本次没有选择账号组")
	}

	// 游戏配置
	if raw, rerr := os.ReadFile(gameConfigPath()); rerr == nil {
		if err := spUploadFile(client, "/opt/tangbot/game.json", raw, "0640", "tangbot:tangbot"); err != nil {
			return steps, err
		}
		add("上传 game.json", true, "来自本机游戏配置")
	} else if os.IsNotExist(rerr) {
		add("上传 game.json", true, "本机没有 game.json，跳过")
	} else {
		add("上传 game.json", false, rerr.Error())
	}

	// 机器人配置
	env := spBotEnv(profile.Bot)
	if err := spUploadFile(client, "/opt/tangbot/tangbot.env", []byte(env), "0600", "root:root"); err != nil {
		return steps, err
	}
	channels := "未配置"
	var chs []string
	if profile.Bot.DeBox.AppKey != "" && profile.Bot.DeBox.ChatID != "" {
		chs = append(chs, "DeBox")
	}
	if profile.Bot.Telegram.Token != "" && profile.Bot.Telegram.ChatID != "" {
		chs = append(chs, "Telegram")
	}
	if len(chs) > 0 {
		channels = strings.Join(chs, " / ")
	}
	add("上传机器人配置", true, channels)

	// 服务与守护
	dailyAt := strings.TrimSpace(profile.DailyAt)
	if dailyAt == "" {
		dailyAt = spDefaultDailyAt()
	}
	if _, _, err := parseDailyAt(dailyAt); err != nil {
		dailyAt = spDefaultDailyAt()
	}
	unit, err := spTextAsset("tangbot.service.tmpl")
	if err != nil {
		return steps, err
	}
	unit = []byte(strings.ReplaceAll(string(unit), "@@DAILY_AT@@", dailyAt))
	if err := spUploadFile(client, "/etc/systemd/system/tangbot.service", unit, "0644", "root:root"); err != nil {
		return steps, err
	}
	guardScript, err := spTextAsset("tangbot-guard.sh")
	if err != nil {
		return steps, err
	}
	if err := spUploadFile(client, "/usr/local/sbin/tangbot-guard.sh", guardScript, "0755", "root:root"); err != nil {
		return steps, err
	}
	guardSvc, err := spTextAsset("tangbot-guard.service")
	if err != nil {
		return steps, err
	}
	if err := spUploadFile(client, "/etc/systemd/system/tangbot-guard.service", guardSvc, "0644", "root:root"); err != nil {
		return steps, err
	}
	guardTimer, err := spTextAsset("tangbot-guard.timer")
	if err != nil {
		return steps, err
	}
	if err := spUploadFile(client, "/etc/systemd/system/tangbot-guard.timer", guardTimer, "0644", "root:root"); err != nil {
		return steps, err
	}
	add("安装服务与守护", true, "systemd · 内存/CPU 限制 · 健康检查")

	// 账号组只保留本次选中的：未选中的组移到 disabled-groups，避免服务器继续运行没选的账号。
	// 不直接删除，用户仍可从 /opt/tangbot/disabled-groups/<时间>/ 取回。
	selectedRemote := map[string]bool{}
	for _, rg := range remoteGroups {
		selectedRemote[rg.Remote] = true
	}
	existingOut, findErr := spRun(client, "find /opt/tangbot/data -mindepth 2 -maxdepth 2 -type f -name keys.json -print 2>/dev/null")
	if findErr != nil {
		return steps, fmt.Errorf("列出服务器已有账号组失败：%v", findErr)
	}
	disabledDir := "/opt/tangbot/disabled-groups/" + ts
	var disabled []string
	for _, line := range strings.Split(existingOut, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "/opt/tangbot/data/") {
			continue
		}
		rel := strings.TrimPrefix(line, "/opt/tangbot/data/")
		parts := strings.SplitN(rel, "/", 2)
		if len(parts) != 2 || parts[1] != "keys.json" {
			continue
		}
		name := parts[0]
		if name == "" || selectedRemote[name] {
			continue
		}
		if _, err := spRun(client, "install -d -m 0700 -o root -g root "+spShellQuote(disabledDir)); err != nil {
			return steps, fmt.Errorf("创建停用账号组目录失败：%v", err)
		}
		if name == "main" {
			if _, err := spRun(client, "install -d -m 0700 -o root -g root "+spShellQuote(disabledDir+"/main")); err != nil {
				return steps, fmt.Errorf("创建停用主组目录失败：%v", err)
			}
			for _, fn := range []string{"keys.json", "keys.json.settings.json", "play-only.json"} {
				src := "/opt/tangbot/data/main/" + fn
				dst := disabledDir + "/main/" + fn
				if _, err := spRun(client, "if [ -e "+spShellQuote(src)+" ]; then mv "+spShellQuote(src)+" "+spShellQuote(dst)+"; fi"); err != nil {
					return steps, fmt.Errorf("停用服务器主组失败：%v", err)
				}
			}
		} else {
			src := "/opt/tangbot/data/" + name
			dst := disabledDir + "/" + name
			if _, err := spRun(client, "mv "+spShellQuote(src)+" "+spShellQuote(dst)); err != nil {
				return steps, fmt.Errorf("停用服务器账号组「%s」失败：%v", name, err)
			}
		}
		disabled = append(disabled, name)
	}
	if len(disabled) > 0 {
		if log != nil {
			log("未选中的账号组已停用：" + strings.Join(disabled, "、") + " → " + disabledDir)
		}
		add("停用未选中的账号组", true, strings.Join(disabled, "、")+" → "+disabledDir)
	}

	if log != nil {
		log("启动 TangBot 服务…")
	}
	if out, err := spRun(client, "systemctl daemon-reload && systemctl enable tangbot.service tangbot-guard.timer >/dev/null 2>&1 && systemctl restart tangbot.service && systemctl restart tangbot-guard.timer"); err != nil {
		return steps, fmt.Errorf("启动服务失败：%v %s", err, strings.TrimSpace(out))
	}
	time.Sleep(5 * time.Second)
	active, aerr := spRun(client, "systemctl is-active tangbot.service")
	if aerr != nil || strings.TrimSpace(active) != "active" {
		logs, _ := spRun(client, "journalctl -u tangbot -n 30 --no-pager 2>/dev/null")
		return steps, fmt.Errorf("服务没有进入 active：%s；最近日志：%s", strings.TrimSpace(active), spRedactToken(logs))
	}
	serviceUp = true
	add("服务状态", true, "active")

	// 部署成功后更新本地配置；不保存账号解锁口令。
	cfg.GroupsRoot = root
	profile.PrimaryGroup = primary
	profile.LastDeployAt = time.Now().Unix()
	profile.DailyAt = dailyAt
	if profile.RememberPassword {
		if serverPw != "" {
			profile.Password = serverPw
		}
	} else {
		profile.Password = ""
	}
	cfg.ActiveServerID = profile.ID
	cfg.OnboardingDone = true
	if _, err := spSaveConfig(cfg); err != nil {
		return steps, fmt.Errorf("服务已部署成功，但保存本地服务器列表失败：%w", err)
	}
	add("保存本地配置", true, "已保存服务器、账号组与机器人配置")
	return steps, nil
}

func spRedactToken(s string) string {
	// 只处理日志里可能出现的 ?t=<登录令牌>。
	re := regexp.MustCompile(`(?i)([?&]t=)[0-9a-f]+`)
	return re.ReplaceAllString(s, "${1}***")
}

// 这个文件只需要 JSON 编码（deploy 的流式响应在 handler 中实现）。
func (s *Server) handleSPDeploy(w http.ResponseWriter, r *http.Request) {
	var req spDeployReq
	if err := s.body(r, &req); err != nil {
		s.fail(w, 400, err)
		return
	}
	flusher, _ := w.(http.Flusher)
	w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	enc := json.NewEncoder(w)
	send := func(v any) {
		_ = enc.Encode(v)
		if flusher != nil {
			flusher.Flush()
		}
	}
	send(map[string]any{"log": "开始部署…"})
	steps, err := s.spDeployServer(req, func(line string) {
		send(map[string]any{"log": line})
	})
	resp := map[string]any{"done": true, "steps": steps}
	if err != nil {
		resp["error"] = err.Error()
	}
	send(resp)
}
