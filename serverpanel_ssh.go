package main

// 服务器操作面板：本机部署密钥、SSH 连接、文件上传、服务器程序下载。

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"embed"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

//go:embed serverpanel_assets
var spAssets embed.FS

func spAsset(name string) ([]byte, error) {
	return spAssets.ReadFile("serverpanel_assets/" + name)
}

func spTextAsset(name string) ([]byte, error) {
	b, err := spAsset(name)
	if err != nil {
		return nil, err
	}
	b = bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n"))
	return b, nil
}

// spEnsureDeployKey 返回本机部署私钥路径和公钥。首次调用时生成 ed25519。
func spEnsureDeployKey() (string, string, error) {
	path, err := spKeyPath()
	if err != nil {
		return "", "", err
	}
	signer, err := spReadDeploySigner(path)
	if err == nil {
		pub := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey())))
		return path, pub, nil
	}
	if !os.IsNotExist(err) {
		return "", "", fmt.Errorf("读取本机部署公钥失败：%w", err)
	}
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", "", err
	}
	block, err := ssh.MarshalPrivateKey(priv, "tangbot-deploy")
	if err != nil {
		return "", "", err
	}
	if err := atomicPrivateWrite(path, pem.EncodeToMemory(block)); err != nil {
		return "", "", fmt.Errorf("保存本机部署公钥失败：%w", err)
	}
	signer, err = ssh.NewSignerFromKey(priv)
	if err != nil {
		return "", "", err
	}
	pub := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey())))
	return path, pub, nil
}

func spReadDeploySigner(path string) (ssh.Signer, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		// 读取失败时保留原始错误，调用方会检查 os.IsNotExist。
		return nil, err
	}
	signer, err := ssh.ParsePrivateKey(raw)
	if err != nil {
		return nil, fmt.Errorf("本机部署私钥不是合法 SSH 私钥：%w", err)
	}
	return signer, nil
}

type spSSHTarget struct {
	Host     string
	User     string
	Password string
	KeyPath  string
	Timeout  time.Duration
}

func spHostAddress(host string) string {
	host = strings.TrimSpace(host)
	if host == "" {
		return ""
	}
	if _, _, err := net.SplitHostPort(host); err == nil {
		return host
	}
	return net.JoinHostPort(host, "22")
}

func (t spSSHTarget) dial() (*ssh.Client, error) {
	host := spHostAddress(t.Host)
	if host == "" {
		return nil, fmt.Errorf("服务器地址为空")
	}
	user := strings.TrimSpace(t.User)
	if user == "" {
		user = "root"
	}
	var auths []ssh.AuthMethod
	if t.KeyPath != "" {
		if signer, err := spReadDeploySigner(t.KeyPath); err == nil {
			auths = append(auths, ssh.PublicKeys(signer))
		} else if !os.IsNotExist(err) {
			return nil, err
		}
	}
	if t.Password != "" {
		auths = append(auths, ssh.Password(t.Password))
	}
	if len(auths) == 0 {
		return nil, fmt.Errorf("没有可用的认证方式（服务器密码或本机公钥）")
	}
	timeout := t.Timeout
	if timeout == 0 {
		timeout = 15 * time.Second
	}
	cfg := &ssh.ClientConfig{
		User:            user,
		Auth:            auths,
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         timeout,
	}
	return ssh.Dial("tcp", host, cfg)
}

func spRun(c *ssh.Client, cmd string) (string, error) {
	sess, err := c.NewSession()
	if err != nil {
		return "", err
	}
	defer sess.Close()
	out, err := sess.CombinedOutput(cmd)
	return string(out), err
}

func spRunInput(c *ssh.Client, cmd string, input []byte) (string, error) {
	sess, err := c.NewSession()
	if err != nil {
		return "", err
	}
	defer sess.Close()
	sess.Stdin = bytes.NewReader(input)
	out, err := sess.CombinedOutput(cmd)
	return string(out), err
}

func spShellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// spUploadFile 通过 SSH 写文件并设置属主/权限。owner 形如 "tangbot:tangbot"。
func spUploadFile(c *ssh.Client, remote string, data []byte, mode, owner string) error {
	sess, err := c.NewSession()
	if err != nil {
		return err
	}
	defer sess.Close()
	sess.Stdin = bytes.NewReader(data)
	out, err := sess.CombinedOutput("cat > " + spShellQuote(remote))
	if err != nil {
		return fmt.Errorf("上传 %s 失败：%v %s", remote, err, strings.TrimSpace(string(out)))
	}
	cmd := "chmod " + mode + " " + spShellQuote(remote)
	if owner != "" {
		cmd = "chown " + owner + " " + spShellQuote(remote) + " && " + cmd
	}
	if _, err := spRun(c, cmd); err != nil {
		return fmt.Errorf("设置 %s 权限失败：%v", remote, err)
	}
	return nil
}

// spIsELFAmd64 只做基本魔数/架构检查，防止误上传 Windows 程序或下载到错误页面。
func spIsELFAmd64(data []byte) bool {
	if len(data) < 64 || data[0] != 0x7f || data[1] != 'E' || data[2] != 'L' || data[3] != 'F' {
		return false
	}
	if data[4] != 2 { // 64-bit
		return false
	}
	if data[5] != 1 { // little-endian
		return false
	}
	// e_machine（小端）0x3e = x86-64
	if data[18] != 0x3e || data[19] != 0 {
		return false
	}
	return true
}

func spValidELFAmd64File(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	head := make([]byte, 64)
	if _, err := io.ReadFull(f, head); err != nil {
		return false
	}
	return spIsELFAmd64(head)
}

// spResolveServerBinary 优先使用同目录/缓存里的 Linux 服务器程序；没有则从 GitHub Release 下载。
func spResolveServerBinary(log func(string)) (string, error) {
	if env := strings.TrimSpace(os.Getenv("TANGBOT_SERVER_BINARY")); env != "" {
		if spValidELFAmd64File(env) {
			return env, nil
		}
		return "", fmt.Errorf("TANGBOT_SERVER_BINARY 不是合法的 Linux amd64 程序：%s", env)
	}
	dir, err := spPanelDir()
	if err != nil {
		return "", err
	}
	candidates := []string{
		filepath.Join(programDir(), "tangbot-linux-amd64"),
		filepath.Join(dir, "tangbot-linux-amd64"),
		filepath.Join(spBaseDir(), "tangbot-linux-amd64"),
	}
	for _, p := range candidates {
		if spValidELFAmd64File(p) {
			return p, nil
		}
	}
	if log != nil {
		log("本机没有 tangbot-linux-amd64，正在从 GitHub Release 下载（约 13 MB）…")
	}
	target := filepath.Join(dir, "tangbot-linux-amd64")
	if err := spDownloadServerBinary(target, log); err != nil {
		return "", fmt.Errorf("%w；也可以把 tangbot-linux-amd64 放到程序同目录后重试", err)
	}
	if !spValidELFAmd64File(target) {
		_ = os.Remove(target)
		return "", fmt.Errorf("下载的服务器程序不是合法 Linux amd64 ELF")
	}
	if log != nil {
		log("服务器程序下载完成：" + target)
	}
	return target, nil
}

func spDownloadServerBinary(dst string, log func(string)) error {
	url := strings.TrimSpace(os.Getenv("TANGBOT_SERVER_BINARY_URL"))
	if url == "" {
		url = "https://github.com/Arpheis9527/tangbot/releases/latest/download/tangbot-linux-amd64"
	}
	client := &http.Client{Timeout: 10 * time.Minute}
	resp, err := client.Get(url)
	if err != nil {
		return fmt.Errorf("下载服务器程序失败：%w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("下载服务器程序失败：HTTP %d", resp.StatusCode)
	}
	tmp := dst + ".download"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0700)
	if err != nil {
		return err
	}
	written := int64(0)
	lastLog := time.Now()
	buf := make([]byte, 256<<10)
	cleanup := true
	defer func() {
		_ = f.Close()
		if cleanup {
			_ = os.Remove(tmp)
		}
	}()
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := f.Write(buf[:n]); werr != nil {
				return werr
			}
			written += int64(n)
			if log != nil && time.Since(lastLog) > 2*time.Second {
				log(fmt.Sprintf("已下载 %.1f MB…", float64(written)/(1<<20)))
				lastLog = time.Now()
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return rerr
		}
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if !spValidELFAmd64File(tmp) {
		return fmt.Errorf("下载的文件不是合法 Linux amd64 ELF")
	}
	if err := os.Rename(tmp, dst); err != nil {
		return err
	}
	cleanup = false
	return nil
}
