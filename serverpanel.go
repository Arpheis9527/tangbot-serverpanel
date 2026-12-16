package main

// 服务器操作面板的后端：本地配置、账号组选择/校验、机器人测试等。
// SSH 部署与远端操作在 serverpanel_ssh.go。

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const spConfigVersion = 1
const spEmptyGroupMarker = ".panel-empty-group"

type SPBotDeBox struct {
	AppKey   string `json:"appKey,omitempty"`
	ChatID   string `json:"chatId,omitempty"`
	ChatType string `json:"chatType,omitempty"` // private / group
}

type SPBotTelegram struct {
	Token  string `json:"token,omitempty"`
	ChatID string `json:"chatId,omitempty"`
}

type SPBotConfig struct {
	DeBox    SPBotDeBox    `json:"debox,omitempty"`
	Telegram SPBotTelegram `json:"telegram,omitempty"`
}

type SPServer struct {
	ID               string      `json:"id"`
	Host             string      `json:"host"`
	User             string      `json:"user,omitempty"`
	RememberPassword bool        `json:"rememberPassword,omitempty"`
	Password         string      `json:"password,omitempty"`
	Groups           []string    `json:"groups,omitempty"`
	PrimaryGroup     string      `json:"primaryGroup,omitempty"`
	Bot              SPBotConfig `json:"bot,omitempty"`
	DailyAt          string      `json:"dailyAt,omitempty"`
	CreatedAt        int64       `json:"createdAt,omitempty"`
	LastDeployAt     int64       `json:"lastDeployAt,omitempty"`
}

type SPPanelConfig struct {
	Version        int        `json:"version"`
	OnboardingDone bool       `json:"onboardingDone,omitempty"`
	ActiveServerID string     `json:"activeServerId,omitempty"`
	GroupsRoot     string     `json:"groupsRoot,omitempty"`
	ResultsDir     string     `json:"resultsDir,omitempty"`
	Servers        []SPServer `json:"servers,omitempty"`
}

type SPGroupInfo struct {
	Name       string `json:"name"`
	HasKeys    bool   `json:"hasKeys"`
	HasSetting bool   `json:"hasSettings,omitempty"`
	HasPlay    bool   `json:"hasPlayOnly,omitempty"`
}

var spCfgMu sync.Mutex

// spBaseDir 是本面板自己的用户数据目录。
// 服务器面板配置和本面板专用 SSH 私钥放在其下的 panel 子目录，
// 不读取也不写入本地 TangBot 的 TangBot/TangBotDeploy 目录。
func spBaseDir() string {
	if d := strings.TrimSpace(os.Getenv("TANGBOT_SERVERPANEL_HOME")); d != "" {
		return d
	}
	if d := userConfigRoot(); d != "" {
		return d
	}
	return filepath.Join(programDir(), panelAppID)
}

// spPanelDir 创建并收紧面板专用目录的权限。
func spPanelDir() (string, error) {
	base := spBaseDir()
	if err := os.MkdirAll(base, 0700); err != nil {
		return "", err
	}
	dir := filepath.Join(base, "panel")
	_, statErr := os.Stat(dir)
	created := os.IsNotExist(statErr)
	if created {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return "", err
		}
	}
	if statErr != nil && !created {
		return "", statErr
	}
	if err := protectDirectory(dir, created); err != nil {
		return "", err
	}
	return dir, nil
}

func spConfigPath() (string, error) {
	dir, err := spPanelDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "server-panel.json"), nil
}

func spKeyPath() (string, error) {
	dir, err := spPanelDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "id_ed25519"), nil
}

func spNewID() string {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("srv-%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(buf)
}

func spNormalizeGroups(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, raw := range in {
		name := strings.TrimSpace(raw)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, name)
	}
	return out
}

func spPickPrimaryGroup(groups []string) string {
	for _, g := range groups {
		if sanitizeGroup(g) == "main" {
			return g
		}
	}
	if len(groups) > 0 {
		return groups[0]
	}
	return ""
}

func spDefaultDailyAt() string { return "01:00" }

func spNormalizeServer(s *SPServer, old *SPServer) {
	s.Host = strings.TrimSpace(s.Host)
	s.User = strings.TrimSpace(s.User)
	if s.User == "" {
		s.User = "root"
	}
	if !s.RememberPassword {
		s.Password = ""
	} else if s.Password == "" && old != nil && old.RememberPassword {
		s.Password = old.Password
	}
	s.Groups = spNormalizeGroups(s.Groups)
	for _, g := range s.Groups {
		if sanitizeGroup(g) == "main" {
			// 服务器端主组固定为 main；本地有 main 组时优先使用它，避免与其它组映射冲突。
			s.PrimaryGroup = g
			break
		}
	}
	s.PrimaryGroup = strings.TrimSpace(s.PrimaryGroup)
	if s.PrimaryGroup != "" {
		found := false
		for _, g := range s.Groups {
			if g == s.PrimaryGroup {
				found = true
				break
			}
		}
		if !found {
			s.PrimaryGroup = ""
		}
	}
	if s.PrimaryGroup == "" {
		s.PrimaryGroup = spPickPrimaryGroup(s.Groups)
	}
	s.Bot.DeBox.AppKey = strings.TrimSpace(s.Bot.DeBox.AppKey)
	s.Bot.DeBox.ChatID = strings.TrimSpace(s.Bot.DeBox.ChatID)
	s.Bot.DeBox.ChatType = strings.ToLower(strings.TrimSpace(s.Bot.DeBox.ChatType))
	if s.Bot.DeBox.ChatType == "" && (s.Bot.DeBox.AppKey != "" || s.Bot.DeBox.ChatID != "") {
		s.Bot.DeBox.ChatType = "private"
	}
	if s.Bot.DeBox.ChatType != "" && s.Bot.DeBox.ChatType != "private" && s.Bot.DeBox.ChatType != "group" {
		s.Bot.DeBox.ChatType = "private"
	}
	s.Bot.Telegram.Token = strings.TrimSpace(s.Bot.Telegram.Token)
	s.Bot.Telegram.ChatID = strings.TrimSpace(s.Bot.Telegram.ChatID)
	s.DailyAt = strings.TrimSpace(s.DailyAt)
	if s.DailyAt == "" {
		s.DailyAt = spDefaultDailyAt()
	}
	if s.CreatedAt == 0 && old != nil {
		s.CreatedAt = old.CreatedAt
	}
	if s.CreatedAt == 0 {
		s.CreatedAt = time.Now().Unix()
	}
}

func spNormalizeConfig(cfg *SPPanelConfig) {
	cfg.Version = spConfigVersion
	cfg.GroupsRoot = strings.TrimSpace(cfg.GroupsRoot)
	cfg.ResultsDir = strings.TrimSpace(cfg.ResultsDir)
	oldByID := map[string]*SPServer{}
	for i := range cfg.Servers {
		if cfg.Servers[i].ID != "" {
			oldByID[cfg.Servers[i].ID] = &cfg.Servers[i]
		}
	}
	// 用旧的已保存密码补全“记住密码但本次没有回传密码”的情况；由于 config 保存是整份覆盖，
	// 这里先记住按 ID 传入的密码，之后再与磁盘上的旧配置合并。
	for i := range cfg.Servers {
		old := oldByID[cfg.Servers[i].ID]
		spNormalizeServer(&cfg.Servers[i], old)
	}
	// 去掉空 host 或重复 ID
	var servers []SPServer
	seenID := map[string]bool{}
	for _, s := range cfg.Servers {
		if s.Host == "" || seenID[s.ID] {
			continue
		}
		seenID[s.ID] = true
		servers = append(servers, s)
	}
	cfg.Servers = servers
	if cfg.ActiveServerID != "" {
		found := false
		for _, s := range cfg.Servers {
			if s.ID == cfg.ActiveServerID {
				found = true
				break
			}
		}
		if !found {
			cfg.ActiveServerID = ""
		}
	}
	if cfg.ActiveServerID == "" && len(cfg.Servers) > 0 {
		cfg.ActiveServerID = cfg.Servers[0].ID
	}
	if len(cfg.Servers) == 0 {
		cfg.OnboardingDone = false
	}
}

func spLoadConfig() (*SPPanelConfig, error) {
	spCfgMu.Lock()
	defer spCfgMu.Unlock()
	return spLoadConfigLocked()
}

func spLoadConfigLocked() (*SPPanelConfig, error) {
	path, err := spConfigPath()
	if err != nil {
		return nil, err
	}
	cfg := &SPPanelConfig{Version: spConfigVersion}
	body, err := readPrivateFile(path)
	if os.IsNotExist(err) {
		return cfg, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(body, cfg); err != nil {
		return nil, fmt.Errorf("server-panel.json 不是合法 JSON：%w", err)
	}
	spNormalizeConfig(cfg)
	return cfg, nil
}

func spSaveConfig(cfg *SPPanelConfig) (*SPPanelConfig, error) {
	spCfgMu.Lock()
	defer spCfgMu.Unlock()
	old, _ := spLoadConfigLocked()
	oldByID := map[string]SPServer{}
	if old != nil {
		for _, s := range old.Servers {
			oldByID[s.ID] = s
		}
	}
	// 合并已保存的密码：记住密码且本次没传密码时沿用旧值。
	for i := range cfg.Servers {
		s := &cfg.Servers[i]
		if s.ID == "" {
			s.ID = spNewID()
		}
		var oldp *SPServer
		if v, ok := oldByID[s.ID]; ok {
			vv := v
			oldp = &vv
		}
		spNormalizeServer(s, oldp)
	}
	spNormalizeConfig(cfg)
	// 写入前再清一次（保证 remember=false 时绝不落盘）
	for i := range cfg.Servers {
		if !cfg.Servers[i].RememberPassword {
			cfg.Servers[i].Password = ""
		}
	}
	path, err := spConfigPath()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	body, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := atomicPrivateWrite(path, body); err != nil {
		return nil, err
	}
	return cfg, nil
}

func spFindServer(cfg *SPPanelConfig, id string) (*SPServer, int) {
	for i := range cfg.Servers {
		if cfg.Servers[i].ID == id {
			return &cfg.Servers[i], i
		}
	}
	return nil, -1
}

// spExpandPath 处理 ~ 并通过绝对路径规范化。
func spExpandPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if strings.HasPrefix(p, "~") {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			p = filepath.Join(home, strings.TrimPrefix(p, "~"))
		}
	}
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	return filepath.Clean(p)
}

func spGroupRoot(s *Server, cfg *SPPanelConfig) string {
	if cfg != nil && strings.TrimSpace(cfg.GroupsRoot) != "" {
		return spExpandPath(cfg.GroupsRoot)
	}
	if s != nil {
		if root := s.groupRoot(); root != "" {
			return spExpandPath(root)
		}
	}
	return spExpandPath(dataRoot())
}

func spGroupInfo(root string) []SPGroupInfo {
	nameSet := map[string]bool{}
	for _, name := range listGroups(root) {
		nameSet[name] = true
	}
	// 本面板“新建账号组”会留下一个标记文件；这样的空组也要显示出来，
	// 让用户知道它已经创建，但需要先在本地导入账号才能选择上传。
	if entries, err := os.ReadDir(root); err == nil {
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			name := e.Name()
			if name == "" || strings.HasPrefix(name, ".") || nameSet[name] {
				continue
			}
			if _, err := os.Stat(filepath.Join(root, name, spEmptyGroupMarker)); err == nil {
				nameSet[name] = true
			}
		}
	}
	names := make([]string, 0, len(nameSet))
	for name := range nameSet {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]SPGroupInfo, 0, len(names))
	for _, name := range names {
		dir := filepath.Join(root, name)
		_, keyErr := os.Stat(filepath.Join(dir, "keys.json"))
		info := SPGroupInfo{Name: name, HasKeys: keyErr == nil}
		if _, err := os.Stat(filepath.Join(dir, "keys.json.settings.json")); err == nil {
			info.HasSetting = true
		}
		if _, err := os.Stat(filepath.Join(dir, "play-only.json")); err == nil {
			info.HasPlay = true
		}
		out = append(out, info)
	}
	return out
}

// ---------- HTTP handlers ----------

func (s *Server) handleSPState(w http.ResponseWriter, r *http.Request) {
	cfg, err := spLoadConfig()
	if err != nil {
		s.fail(w, 500, err)
		return
	}
	root := spGroupRoot(s, cfg)
	if cfg.GroupsRoot == "" {
		cfg.GroupsRoot = root
	}
	s.writeJSON(w, 200, map[string]any{
		"config":            cfg,
		"defaultGroupsRoot": spExpandPath(s.groupRoot()),
		"groupsRoot":        root,
		"defaultResultsDir": spDefaultDownloadsDir(),
		"version":           appVersion,
	})
}

func (s *Server) handleSPConfigSave(w http.ResponseWriter, r *http.Request) {
	var cfg SPPanelConfig
	if err := s.body(r, &cfg); err != nil {
		s.fail(w, 400, err)
		return
	}
	// 账号解锁密码绝不进入配置请求。这里只接收服务器面板配置。
	saved, err := spSaveConfig(&cfg)
	if err != nil {
		s.fail(w, 400, err)
		return
	}
	s.writeJSON(w, 200, map[string]any{"config": saved})
}

func (s *Server) handleSPGroups(w http.ResponseWriter, r *http.Request) {
	cfg, err := spLoadConfig()
	if err != nil {
		s.fail(w, 500, err)
		return
	}
	root := strings.TrimSpace(r.URL.Query().Get("root"))
	if root == "" {
		root = spGroupRoot(s, cfg)
	} else {
		root = spExpandPath(root)
	}
	// 如果用户选的是某个具体的组目录，自动上溯到它的父目录，按单组列出。
	if st, err := os.Stat(root); err == nil && st.IsDir() {
		if _, err := os.Stat(filepath.Join(root, "keys.json")); err == nil {
			if parent := filepath.Dir(root); parent != "" && parent != root {
				root = parent
			}
		}
	}
	if st, err := os.Stat(root); err != nil || !st.IsDir() {
		s.fail(w, 400, fmt.Errorf("本地账户组路径不存在或不是目录：%s", root))
		return
	}
	groups := spGroupInfo(root)
	s.writeJSON(w, 200, map[string]any{
		"root":    root,
		"groups":  groups,
		"default": spExpandPath(s.groupRoot()),
	})
}

func spValidateGroupsUnderRoot(root string, groups []string) ([]string, error) {
	root = spExpandPath(root)
	info := spGroupInfo(root)
	have := map[string]SPGroupInfo{}
	for _, g := range info {
		have[g.Name] = g
	}
	var out []string
	for _, g := range groups {
		g = strings.TrimSpace(g)
		if g == "" {
			continue
		}
		gi, ok := have[g]
		if !ok {
			return nil, fmt.Errorf("账号组「%s」在 %s 里不存在（或还没有 keys.json）", g, root)
		}
		if !gi.HasKeys {
			return nil, fmt.Errorf("账号组「%s」还是空组，请先导入账号", g)
		}
		out = append(out, g)
	}
	return out, nil
}

func spVerifyGroupPassword(root, group, password string) error {
	path := groupVaultPath(root, group)
	ks := NewKeystore(path, 0)
	if err := ks.Load(); err != nil {
		return err
	}
	defer ks.Lock()
	if err := ks.Unlock(password); err != nil {
		return err
	}
	return nil
}

func (s *Server) handleSPVerify(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Root     string   `json:"root"`
		Groups   []string `json:"groups"`
		Password string   `json:"password"`
	}
	if err := s.body(r, &b); err != nil {
		s.fail(w, 400, err)
		return
	}
	cfg, err := spLoadConfig()
	if err != nil {
		s.fail(w, 500, err)
		return
	}
	root := spGroupRoot(s, cfg)
	if strings.TrimSpace(b.Root) != "" {
		root = spExpandPath(b.Root)
	}
	groups, err := spValidateGroupsUnderRoot(root, b.Groups)
	if err != nil {
		s.fail(w, 400, err)
		return
	}
	type result struct {
		Group string `json:"group"`
		OK    bool   `json:"ok"`
		Error string `json:"error,omitempty"`
	}
	var results []result
	allOK := true
	for _, g := range groups {
		r := result{Group: g}
		if err := spVerifyGroupPassword(root, g, b.Password); err != nil {
			r.Error = "密码不正确或密钥文件损坏"
			allOK = false
		} else {
			r.OK = true
		}
		results = append(results, r)
	}
	s.writeJSON(w, 200, map[string]any{"ok": allOK, "results": results, "root": root})
}

func (s *Server) handleSPGroupCreate(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Root string `json:"root"`
		Name string `json:"name"`
	}
	if err := s.body(r, &b); err != nil {
		s.fail(w, 400, err)
		return
	}
	cfg, err := spLoadConfig()
	if err != nil {
		s.fail(w, 500, err)
		return
	}
	root := spGroupRoot(s, cfg)
	if strings.TrimSpace(b.Root) != "" {
		root = spExpandPath(b.Root)
	}
	if st, err := os.Stat(root); err != nil || !st.IsDir() {
		s.fail(w, 400, fmt.Errorf("本地账户组路径不存在：%s", root))
		return
	}
	name := sanitizeGroup(b.Name)
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(dir, 0700); err != nil {
		s.fail(w, 400, fmt.Errorf("创建账号组目录失败：%w", err))
		return
	}
	if err := protectDirectory(dir, true); err != nil {
		s.fail(w, 400, err)
		return
	}
	if err := atomicPrivateWrite(filepath.Join(dir, spEmptyGroupMarker), []byte("empty group created by TangBot server panel\n")); err != nil {
		s.fail(w, 400, fmt.Errorf("创建账号组标记失败：%w", err))
		return
	}
	s.writeJSON(w, 200, map[string]any{"group": name, "root": root})
}

// handleSPGroupImport 把指定路径下的账号组复制到本机的默认账号组根目录。
// 已存在的组不覆盖，返回每个组的导入结果。
func (s *Server) handleSPGroupImport(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Root   string   `json:"root"`
		Groups []string `json:"groups"`
	}
	if err := s.body(r, &b); err != nil {
		s.fail(w, 400, err)
		return
	}
	srcRoot := spExpandPath(b.Root)
	if srcRoot == "" {
		s.fail(w, 400, fmt.Errorf("缺少来源路径"))
		return
	}
	if st, err := os.Stat(srcRoot); err != nil || !st.IsDir() {
		s.fail(w, 400, fmt.Errorf("来源路径不存在：%s", srcRoot))
		return
	}
	dstRoot := spExpandPath(s.groupRoot())
	groups, err := spValidateGroupsUnderRoot(srcRoot, b.Groups)
	if err != nil {
		s.fail(w, 400, err)
		return
	}
	if spExpandPath(srcRoot) == dstRoot {
		s.fail(w, 400, fmt.Errorf("来源已经是本机账号组目录，不需要导入"))
		return
	}
	type result struct {
		Group string `json:"group"`
		OK    bool   `json:"ok"`
		Error string `json:"error,omitempty"`
	}
	var results []result
	for _, g := range groups {
		res := result{Group: g}
		srcDir := filepath.Join(srcRoot, g)
		dstDir := filepath.Join(dstRoot, g)
		if _, err := os.Stat(filepath.Join(dstDir, "keys.json")); err == nil {
			res.Error = "本机已有同名账号组，未覆盖"
			results = append(results, res)
			continue
		}
		if err := os.MkdirAll(dstDir, 0700); err != nil {
			res.Error = err.Error()
			results = append(results, res)
			continue
		}
		if err := protectDirectory(dstDir, true); err != nil {
			res.Error = err.Error()
			results = append(results, res)
			continue
		}
		copyNames := []string{"keys.json", "keys.json.settings.json", "play-only.json"}
		ok := true
		for _, name := range copyNames {
			raw, err := os.ReadFile(filepath.Join(srcDir, name))
			if err != nil {
				if os.IsNotExist(err) {
					continue
				}
				ok = false
				res.Error = "读取 " + name + " 失败：" + err.Error()
				break
			}
			if err := atomicPrivateWrite(filepath.Join(dstDir, name), raw); err != nil {
				ok = false
				res.Error = "写入 " + name + " 失败：" + err.Error()
				break
			}
		}
		res.OK = ok
		results = append(results, res)
	}
	s.writeJSON(w, 200, map[string]any{"ok": true, "root": dstRoot, "results": results})
}

func (s *Server) handleSPKey(w http.ResponseWriter, r *http.Request) {
	path, pub, err := spEnsureDeployKey()
	if err != nil {
		s.fail(w, 500, err)
		return
	}
	s.writeJSON(w, 200, map[string]any{
		"path":   path,
		"public": pub,
	})
}

func (s *Server) handleSPBotTest(w http.ResponseWriter, r *http.Request) {
	var b SPBotConfig
	if err := s.body(r, &b); err != nil {
		s.fail(w, 400, err)
		return
	}
	if b.DeBox.AppKey == "" && b.DeBox.ChatID == "" && b.Telegram.Token == "" && b.Telegram.ChatID == "" {
		s.fail(w, 400, fmt.Errorf("没有可测试的机器人配置"))
		return
	}
	text := "TangBot 服务器面板：机器人推送测试成功。"
	var errs []string
	if b.DeBox.AppKey != "" || b.DeBox.ChatID != "" {
		if err := notifyDeBoxSend(spTrim(b.DeBox.AppKey), spTrim(b.DeBox.ChatID), spTrim(b.DeBox.ChatType), text); err != nil {
			errs = append(errs, "DeBox："+err.Error())
		}
	}
	if b.Telegram.Token != "" || b.Telegram.ChatID != "" {
		if err := notifyTelegramSend(spTrim(b.Telegram.Token), spTrim(b.Telegram.ChatID), text); err != nil {
			errs = append(errs, "Telegram："+err.Error())
		}
	}
	if len(errs) > 0 {
		s.fail(w, 400, fmt.Errorf("%s", strings.Join(errs, "；")))
		return
	}
	s.writeJSON(w, 200, map[string]any{"ok": true})
}

func spTrim(s string) string { return strings.TrimSpace(s) }

var spAllowedOpenHosts = map[string]bool{
	"www.aliyun.com":           true,
	"aliyun.com":               true,
	"www.namecheap.com":        true,
	"namecheap.com":            true,
	"docs.debox.pro":           true,
	"developer.debox.pro":      true,
	"core.telegram.org":        true,
	"t.me":                     true,
	"www.fastlane.xyz":         true,
	"fastlane-labs.gitbook.io": true,
}

func (s *Server) handleSPOpenURL(w http.ResponseWriter, r *http.Request) {
	var b struct {
		URL string `json:"url"`
	}
	if err := s.body(r, &b); err != nil {
		s.fail(w, 400, err)
		return
	}
	u, err := url.Parse(strings.TrimSpace(b.URL))
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || !spAllowedOpenHosts[strings.ToLower(u.Hostname())] {
		s.fail(w, 400, fmt.Errorf("不允许打开这个地址"))
		return
	}
	go openBrowser(u.String())
	s.writeJSON(w, 200, map[string]any{"ok": true})
}

// handleSPOpenGuide 用默认浏览器打开随程序分发的机器人教程页。
// 只根据请求的 Host 构造同源地址，避免把它变成任意外链打开器。
func (s *Server) handleSPOpenGuide(w http.ResponseWriter, r *http.Request) {
	if !localHost(r.Host) {
		s.fail(w, 403, fmt.Errorf("只接受本机访问"))
		return
	}
	go openBrowser("http://" + r.Host + "/bot-guide.html")
	s.writeJSON(w, 200, map[string]any{"ok": true})
}

func spDefaultDownloadsDir() string {
	if d := strings.TrimSpace(spSystemDownloadsDir()); d != "" {
		return d
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		dir := filepath.Join(home, "Downloads")
		if st, err := os.Stat(dir); err == nil && st.IsDir() {
			return dir
		}
		return dir
	}
	return ""
}
