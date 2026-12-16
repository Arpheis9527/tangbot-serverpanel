// 改密码拖拽启动器：把拖进来的文件/文件夹转给同目录的 tangbot-cli.exe -reencrypt。
// 没带参数时保持窗口，允许直接粘贴路径；结束后弹结果框并打开输出文件夹。
package main

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

var msgBox = syscall.NewLazyDLL("user32.dll").NewProc("MessageBoxW")

func messageBox(title, text string) {
	if os.Getenv("TANGBOT_NO_MSGBOX") == "1" {
		fmt.Println("[msgbox]", title, "\n", text)
		return
	}
	t, _ := syscall.UTF16PtrFromString(title)
	m, _ := syscall.UTF16PtrFromString(text)
	msgBox.Call(0, uintptr(unsafe.Pointer(m)), uintptr(unsafe.Pointer(t)), 0x40)
}

func main() {
	exe, err := os.Executable()
	dir := "."
	if err == nil {
		dir = filepath.Dir(exe)
	}
	cli := filepath.Join(dir, "tangbot-cli.exe")
	if _, err := os.Stat(cli); err != nil {
		messageBox("找不到 tangbot-cli.exe", "请把这个 exe 和 tangbot-cli.exe 放在同一个文件夹。\n\n"+cli)
		return
	}

	args := os.Args[1:]
	if len(args) == 0 {
		fmt.Println("TangBot 改密码（源文件不动）")
		fmt.Println("把 keys.json 或账号组文件夹拖进本窗口，或直接粘贴路径，回车；")
		fmt.Println("可以一行一个，直接回车结束输入。")
		fmt.Println()
		sc := bufio.NewScanner(os.Stdin)
		sc.Buffer(make([]byte, 4096), 1024*1024)
		for {
			fmt.Print("路径: ")
			if !sc.Scan() {
				break
			}
			line := strings.TrimSpace(sc.Text())
			if line == "" {
				break
			}
			args = append(args, splitPaths(line)...)
		}
		if len(args) == 0 {
			fmt.Println("\n没有输入路径，退出。")
			return
		}
		fmt.Println()
	}

	cmd := exec.Command(cli, append([]string{"-reencrypt"}, args...)...)
	var buf bytes.Buffer
	cmd.Stdin = os.Stdin
	cmd.Stdout = io.MultiWriter(os.Stdout, &buf)
	cmd.Stderr = io.MultiWriter(os.Stderr, &buf)
	runErr := cmd.Run()

	out := buf.String()
	var outputs []string
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "已生成：") {
			if i := strings.Index(line, "："); i >= 0 {
				p := strings.TrimSpace(line[i+len("："):])
				if j := strings.Index(p, "（"); j > 0 {
					p = p[:j]
				}
				outputs = append(outputs, p)
			}
		}
	}
	seen := map[string]bool{}
	var dirs []string
	for _, o := range outputs {
		d := o
		if !strings.Contains(filepath.Base(d), "改密输出-") {
			d = filepath.Dir(d)
		}
		if !seen[d] {
			seen[d] = true
			dirs = append(dirs, d)
		}
	}
	logPath := filepath.Join(dir, "改密日志-"+time.Now().Format("20060102-150405")+".txt")
	_ = os.WriteFile(logPath, []byte(out), 0o644)

	status := "完成"
	if runErr != nil {
		status = "失败"
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "结果：%s\n\n", status)
	if len(dirs) > 0 {
		sb.WriteString("新文件已生成：\n")
		for _, d := range dirs {
			sb.WriteString(d + "\n")
		}
		sb.WriteString("\n源文件未修改、未删除。\n\n")
		_ = exec.Command("explorer.exe", dirs[0]).Start()
	} else {
		tail := out
		if len(tail) > 1200 {
			tail = tail[len(tail)-1200:]
		}
		sb.WriteString(tail + "\n\n")
	}
	fmt.Fprintf(&sb, "完整日志：%s", logPath)
	messageBox("TangBot 改密码 · "+status, sb.String())

	fmt.Print("\n按回车退出…")
	_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
}

// splitPaths 从一行里取出路径：优先取引号里的内容，否则整行当一个路径。
func splitPaths(line string) []string {
	var out []string
	re := regexp.MustCompile(`"([^"]+)"`)
	for _, m := range re.FindAllStringSubmatch(line, -1) {
		out = append(out, strings.TrimSpace(m[1]))
	}
	if len(out) == 0 {
		out = append(out, strings.TrimSpace(line))
	}
	return out
}
