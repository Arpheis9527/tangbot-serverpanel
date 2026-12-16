package main

// 服务器操作面板：连接检测、运行状态、启停/更新、拉取结果文件。

import (
	"bytes"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

type spConnReq struct {
	ServerID string `json:"serverId"`
	Password string `json:"password,omitempty"`
}

func (s *Server) spProfileForRequest(id string) (*SPPanelConfig, *SPServer, error) {
	cfg, err := spLoadConfig()
	if err != nil {
		return nil, nil, err
	}
	profile, _ := spFindServer(cfg, strings.TrimSpace(id))
	if profile == nil {
		return nil, nil, fmt.Errorf("找不到服务器配置")
	}
	return cfg, profile, nil
}

func spDialProfile(profile *SPServer, transientPassword string) (*ssh.Client, error) {
	keyPath, _, err := spEnsureDeployKey()
	if err != nil {
		return nil, err
	}
	pw := spEffectiveServerPassword(profile, transientPassword)
	target := spSSHTarget{Host: profile.Host, User: profile.User, Password: pw, KeyPath: keyPath}
	c, err := target.dial()
	if err != nil {
		if pw == "" {
			return nil, fmt.Errorf("SSH 连接失败：%w；请先在编辑页填写服务器密码，或把本机公钥加入服务器", err)
		}
		return nil, fmt.Errorf("SSH 连接失败：%w", err)
	}
	return c, nil
}

func (s *Server) handleSPProbe(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ServerID string `json:"serverId"`
		Host     string `json:"host"`
		User     string `json:"user"`
		Password string `json:"password"`
	}
	if err := s.body(r, &req); err != nil {
		s.fail(w, 400, err)
		return
	}
	var profile *SPServer
	if strings.TrimSpace(req.ServerID) != "" {
		_, p, err := s.spProfileForRequest(req.ServerID)
		if err != nil {
			s.fail(w, 400, err)
			return
		}
		profile = p
	} else {
		host := strings.TrimSpace(req.Host)
		if host == "" {
			s.fail(w, 400, fmt.Errorf("请填写服务器 IP"))
			return
		}
		user := strings.TrimSpace(req.User)
		if user == "" {
			user = "root"
		}
		profile = &SPServer{Host: host, User: user, Password: req.Password}
	}
	c, err := spDialProfile(profile, req.Password)
	if err != nil {
		s.fail(w, 400, err)
		return
	}
	defer c.Close()
	steps := spProbeServer(c)
	s.writeJSON(w, 200, map[string]any{"steps": steps})
}

func spProbeServer(c *ssh.Client) []spStep {
	var steps []spStep
	add := func(name, cmd string) {
		out, err := spRun(c, cmd)
		step := spStep{Name: name, OK: err == nil, Out: strings.TrimSpace(out)}
		if err != nil && step.Out == "" {
			step.Out = err.Error()
		}
		steps = append(steps, step)
	}
	add("系统", `grep PRETTY_NAME /etc/os-release | cut -d= -f2 | tr -d '"'`)
	add("CPU/内存", `nproc; free -m | awk 'NR==2{print $2" MB"}'`)
	add("磁盘", `df -h / | tail -1`)
	add("systemd", `systemctl --version | head -1`)
	add("已有 TangBot", `systemctl is-active tangbot 2>/dev/null || echo 未安装`)
	add("端口", `ss -lnt | awk 'NR>1{print $4}' | grep -E ':(22|8977)$' | sort -u`)
	return steps
}

type spStatusResult struct {
	Active        string `json:"active"`
	Sub           string `json:"sub"`
	Since         string `json:"since"`
	Resources     string `json:"resources"`
	Health        string `json:"health"`
	Daily         string `json:"daily"`
	Logs          string `json:"logs"`
	HealthReached bool   `json:"healthReached"`
	DailyReached  bool   `json:"dailyReached"`
}

func (s *Server) handleSPStatus(w http.ResponseWriter, r *http.Request) {
	var req spConnReq
	if err := s.body(r, &req); err != nil {
		s.fail(w, 400, err)
		return
	}
	_, profile, err := s.spProfileForRequest(req.ServerID)
	if err != nil {
		s.fail(w, 400, err)
		return
	}
	c, err := spDialProfile(profile, req.Password)
	if err != nil {
		s.fail(w, 400, err)
		return
	}
	defer c.Close()
	st, err := spStatusServer(c)
	if err != nil {
		s.fail(w, 400, err)
		return
	}
	s.writeJSON(w, 200, st)
}

func spStatusServer(c *ssh.Client) (*spStatusResult, error) {
	st := &spStatusResult{}
	active, _ := spRun(c, "systemctl is-active tangbot.service")
	st.Active = strings.TrimSpace(active)
	sub, _ := spRun(c, "systemctl show -p SubState --value tangbot.service")
	st.Sub = strings.TrimSpace(sub)
	since, _ := spRun(c, "systemctl show -p ActiveEnterTimestamp --value tangbot.service")
	st.Since = strings.TrimSpace(since)
	res, _ := spRun(c, "systemctl show -p MemoryCurrent,MemoryHigh,MemoryMax,NRestarts --no-pager tangbot.service")
	st.Resources = strings.TrimSpace(res)
	logs, _ := spRun(c, "journalctl -u tangbot -n 80 --no-pager 2>/dev/null")
	st.Logs = spRedactToken(logs)

	token, _ := spRun(c, "cat /opt/tangbot/data/main/.token 2>/dev/null")
	token = strings.TrimSpace(token)
	if token != "" {
		hdr := spShellQuote("X-Token: " + token)
		health, herr := spRun(c, fmt.Sprintf("curl -sS -m 15 -H %s http://127.0.0.1:8977/api/health", hdr))
		st.Health = strings.TrimSpace(health)
		st.HealthReached = herr == nil
		daily, derr := spRun(c, fmt.Sprintf("curl -sS -m 10 -H %s http://127.0.0.1:8977/api/daily/status", hdr))
		st.Daily = strings.TrimSpace(daily)
		st.DailyReached = derr == nil
	}
	return st, nil
}

type spActionReq struct {
	ServerID string `json:"serverId"`
	Password string `json:"password,omitempty"`
	Action   string `json:"action"`
}

func (s *Server) handleSPAction(w http.ResponseWriter, r *http.Request) {
	var req spActionReq
	if err := s.body(r, &req); err != nil {
		s.fail(w, 400, err)
		return
	}
	_, profile, err := s.spProfileForRequest(req.ServerID)
	if err != nil {
		s.fail(w, 400, err)
		return
	}
	c, err := spDialProfile(profile, req.Password)
	if err != nil {
		s.fail(w, 400, err)
		return
	}
	defer c.Close()
	action := strings.ToLower(strings.TrimSpace(req.Action))
	switch action {
	case "start", "restart":
		out, err := spRun(c, "systemctl "+action+" tangbot.service; sleep 1; systemctl is-active tangbot.service")
		if err != nil {
			s.fail(w, 400, fmt.Errorf("%s 失败：%v %s", action, err, strings.TrimSpace(out)))
			return
		}
		s.writeJSON(w, 200, map[string]any{"ok": true, "out": strings.TrimSpace(out)})
	case "stop":
		out, err := spRun(c, "systemctl stop tangbot.service; sleep 1; systemctl is-active tangbot.service || true")
		if err != nil {
			s.fail(w, 400, fmt.Errorf("stop 失败：%v %s", err, strings.TrimSpace(out)))
			return
		}
		s.writeJSON(w, 200, map[string]any{"ok": true, "out": strings.TrimSpace(out)})
	case "logs":
		out, err := spRun(c, "journalctl -u tangbot -n 200 --no-pager 2>/dev/null")
		if err != nil {
			s.fail(w, 400, fmt.Errorf("读取日志失败：%v", err))
			return
		}
		s.writeJSON(w, 200, map[string]any{"ok": true, "out": spRedactToken(out)})
	case "update":
		binPath, err := spResolveServerBinary(nil)
		if err != nil {
			s.fail(w, 400, err)
			return
		}
		data, err := os.ReadFile(binPath)
		if err != nil {
			s.fail(w, 400, err)
			return
		}
		if !spIsELFAmd64(data) {
			s.fail(w, 400, fmt.Errorf("服务器程序不是 Linux amd64 ELF"))
			return
		}
		if err := spUploadFile(c, "/tmp/tangbot-panel-new", data, "0755", "root:root"); err != nil {
			s.fail(w, 400, err)
			return
		}
		out, err := spRun(c, "set -e; if [ -f /opt/tangbot/tangbot ]; then cp -p /opt/tangbot/tangbot /opt/tangbot/tangbot.bak."+time.Now().Format("20060102-150405")+"; fi; install -o root -g root -m 0755 /tmp/tangbot-panel-new /opt/tangbot/tangbot; rm -f /tmp/tangbot-panel-new; systemctl restart tangbot.service; sleep 2; systemctl is-active tangbot.service")
		if err != nil {
			s.fail(w, 400, fmt.Errorf("更新失败：%v %s", err, strings.TrimSpace(out)))
			return
		}
		s.writeJSON(w, 200, map[string]any{"ok": true, "out": strings.TrimSpace(out)})
	default:
		s.fail(w, 400, fmt.Errorf("未知操作"))
	}
}

type spPullReq struct {
	ServerID string `json:"serverId"`
	Password string `json:"password,omitempty"`
	Dest     string `json:"dest,omitempty"`
}

type spPulledFile struct {
	Remote string `json:"remote"`
	Local  string `json:"local"`
	Bytes  int    `json:"bytes"`
}

func spSafeFileName(name string) string {
	name = strings.TrimSpace(name)
	repl := strings.NewReplacer(
		"\\", "_", "/", "_", ":", "_", "*", "_", "?", "_", "\"", "_", "<", "_", ">", "_", "|", "_",
		"\r", "_", "\n", "_", "\t", "_",
	)
	name = repl.Replace(name)
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == ".." {
		return "result"
	}
	return name
}

func spUniqueFilePath(dir, name string) string {
	name = spSafeFileName(name)
	ext := filepath.Ext(name)
	base := strings.TrimSuffix(name, ext)
	if base == "" {
		base = "result"
	}
	cand := filepath.Join(dir, name)
	if _, err := os.Stat(cand); os.IsNotExist(err) {
		return cand
	}
	for i := 1; i < 10000; i++ {
		cand = filepath.Join(dir, fmt.Sprintf("%s-%d%s", base, i, ext))
		if _, err := os.Stat(cand); os.IsNotExist(err) {
			return cand
		}
	}
	return filepath.Join(dir, fmt.Sprintf("%s-%d%s", base, time.Now().UnixNano(), ext))
}

// spFetchRemoteFile 直接取二进制内容；不把远端错误信息混进结果。
func spFetchRemoteFile(c *ssh.Client, remote string) ([]byte, error) {
	sess, err := c.NewSession()
	if err != nil {
		return nil, err
	}
	defer sess.Close()
	var out, errBuf bytes.Buffer
	sess.Stdout = &out
	sess.Stderr = &errBuf
	if err := sess.Run("cat -- " + spShellQuote(remote)); err != nil {
		return nil, fmt.Errorf("%v %s", err, strings.TrimSpace(errBuf.String()))
	}
	return out.Bytes(), nil
}

func (s *Server) handleSPPullResults(w http.ResponseWriter, r *http.Request) {
	var req spPullReq
	if err := s.body(r, &req); err != nil {
		s.fail(w, 400, err)
		return
	}
	cfg, profile, err := s.spProfileForRequest(req.ServerID)
	if err != nil {
		s.fail(w, 400, err)
		return
	}
	dest := strings.TrimSpace(req.Dest)
	if dest == "" {
		dest = strings.TrimSpace(cfg.ResultsDir)
	}
	if dest == "" {
		dest = spDefaultDownloadsDir()
	}
	if dest == "" {
		s.fail(w, 400, fmt.Errorf("无法确定下载目录，请手动填写保存路径"))
		return
	}
	dest = spExpandPath(dest)
	if err := os.MkdirAll(dest, 0700); err != nil {
		s.fail(w, 400, fmt.Errorf("创建本地保存目录失败：%w", err))
		return
	}
	c, err := spDialProfile(profile, req.Password)
	if err != nil {
		s.fail(w, 400, err)
		return
	}
	defer c.Close()

	listCmd := "find /opt/tangbot -maxdepth 1 -type f \\( -name '收益*.xlsx' -o -name '全组结果.json' \\) -print 2>/dev/null; " +
		"find /opt/tangbot/data -mindepth 2 -maxdepth 2 -type f \\( -name '收益记录.xlsx' -o -name '收益账本.json' \\) -print 2>/dev/null"
	out, err := spRun(c, listCmd)
	if err != nil {
		s.fail(w, 400, fmt.Errorf("列出服务器结果失败：%v", err))
		return
	}
	var paths []string
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "/opt/tangbot/") {
			paths = append(paths, line)
		}
	}
	sort.Strings(paths)
	var files []spPulledFile
	var errs []string
	for _, remote := range paths {
		base := filepath.Base(remote)
		name := base
		if strings.HasPrefix(remote, "/opt/tangbot/data/") {
			rel := strings.TrimPrefix(remote, "/opt/tangbot/data/")
			parts := strings.SplitN(rel, "/", 2)
			if len(parts) == 2 {
				group := spSafeFileName(parts[0])
				switch base {
				case "收益记录.xlsx":
					name = "收益记录-" + group + ".xlsx"
				case "收益账本.json":
					name = "收益账本-" + group + ".json"
				default:
					name = base
				}
			}
		}
		data, ferr := spFetchRemoteFile(c, remote)
		if ferr != nil {
			errs = append(errs, fmt.Sprintf("%s：%v", remote, ferr))
			continue
		}
		local := spUniqueFilePath(dest, name)
		if werr := os.WriteFile(local, data, 0600); werr != nil {
			errs = append(errs, fmt.Sprintf("%s：%v", remote, werr))
			continue
		}
		files = append(files, spPulledFile{Remote: remote, Local: local, Bytes: len(data)})
	}
	resp := map[string]any{"ok": len(errs) == 0, "dest": dest, "files": files, "count": len(files)}
	if len(errs) > 0 {
		resp["errors"] = errs
	}
	s.writeJSON(w, 200, resp)
}
