//go:build darwin || linux

package main

import (
	"bufio"
	"bytes"
	"context"

	"encoding/json"

	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
	"unicode"
)

func TestInstanceProcessHelper(t *testing.T) {
	if os.Getenv("AGENT_WORKSPACE_F1_HELPER") != "1" {
		return
	}
	for i, arg := range os.Args {
		if arg != "--" {
			continue
		}
		ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		go func() {
			_, _ = io.Copy(io.Discard, os.Stdin)
			cancel()
		}()
		err := run(ctx, os.Args[i+1:], os.Stdout)
		cancel()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		os.Exit(0)
	}
	os.Exit(3)
}

type instanceOutput struct{ bytes.Buffer }

func (output *instanceOutput) Write(body []byte) (int, error) {
	n := len(body)
	_, _ = output.Buffer.Write(body[:min(len(body), 4096-output.Len())])
	return n, nil
}

type instanceProcess struct {
	cmd    *exec.Cmd
	input  io.WriteCloser
	ready  chan string
	done   chan struct{}
	stderr instanceOutput
	err    error
}

func launchInstance(t *testing.T, dir, address string, args ...string) *instanceProcess {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	p := &instanceProcess{ready: make(chan string, 1), done: make(chan struct{})}
	base := []string{"-test.run=^TestInstanceProcessHelper$", "--", "--data-dir", dir, "--listen", address}
	for _, id := range []string{"pi", "codex", "claude", "opencode"} {
		base = append(base, "--provider-path", id+"="+filepath.Join(dir, "missing", id))
	}
	p.cmd = exec.CommandContext(ctx, executable, append(base, args...)...)
	p.cmd.Env = append(os.Environ(), "GORACE="+os.Getenv("GORACE")+" atexit_sleep_ms=0", "AGENT_WORKSPACE_F1_HELPER=1")
	p.cmd.Stderr = &p.stderr
	p.cmd.WaitDelay = time.Second
	p.input, err = p.cmd.StdinPipe()
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	output, err := p.cmd.StdoutPipe()
	if err != nil {
		cancel()
		p.input.Close()
		t.Fatal(err)
	}
	if err := p.cmd.Start(); err != nil {
		cancel()
		p.input.Close()
		t.Fatal(err)
	}
	go func() {
		scanner := bufio.NewScanner(output)
		if scanner.Scan() {
			p.ready <- scanner.Text()
		}
		_, _ = io.Copy(io.Discard, output)
	}()
	go func() {
		p.err = p.cmd.Wait()
		close(p.done)
	}()
	t.Cleanup(func() {
		p.input.Close()
		cancel()
		<-p.done
	})
	return p
}

func (p *instanceProcess) url(t *testing.T) string {
	t.Helper()
	select {
	case line := <-p.ready:
		for _, field := range strings.Fields(line) {
			if strings.HasPrefix(field, "http://") {
				return field
			}
		}
		t.Fatalf("helper did not report startup URL: %s", line)
	case <-p.done:
		t.Fatalf("helper exited before startup: %v %s", p.err, &p.stderr)
	case <-time.After(10 * time.Second):
		t.Fatal("helper startup timed out")
	}
	return ""
}

func (p *instanceProcess) rejected(t *testing.T) {
	t.Helper()
	select {
	case line := <-p.ready:
		t.Fatalf("second process accepted the same data directory: %s", line)
	case <-p.done:
		if p.err == nil || !strings.Contains(p.stderr.String(), "数据目录已被其他本地实例使用") {
			t.Fatalf("expected prompt ownership rejection: %v %s", p.err, &p.stderr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ownership acquisition blocked instead of failing promptly")
	}
}

func (p *instanceProcess) stop(t *testing.T, crash bool) {
	t.Helper()
	if crash {
		if err := p.cmd.Process.Kill(); err != nil {
			t.Fatal(err)
		}
	} else if err := p.input.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-p.done:
		if !crash && p.err != nil {
			t.Fatalf("normal shutdown failed: %v %s", p.err, &p.stderr)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("helper did not stop")
	}
}

func otherListenAddress(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	listener.Close()
	return address
}

func TestInstanceOwnershipAcrossProcesses(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	dir := t.TempDir()
	path := filepath.Join(dir, instanceLockName)
	contents := []byte("999999\nstale ownership text is not a lock\n")
	if err := os.WriteFile(path, contents, 0600); err != nil {
		t.Fatal(err)
	}
	original, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	owner := launchInstance(t, dir, "127.0.0.1:0")
	url := owner.url(t)
	client := &http.Client{Timeout: 2 * time.Second}
	response, err := client.Get(url + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var health struct {
		Status      string `json:"status"`
		Sync        string `json:"sqlite_sync"`
		UserVersion int    `json:"user_version"`
	}
	if err := json.NewDecoder(response.Body).Decode(&health); err != nil || response.StatusCode != 200 || health.Status != "ok" || health.Sync != "full" || health.UserVersion != 100 {
		t.Fatalf("health: status=%d, body=%+v, error=%v", response.StatusCode, health, err)
	}
	second := launchInstance(t, dir, otherListenAddress(t))
	second.rejected(t)
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(dir, alias); err != nil {
		t.Fatal(err)
	}
	launchInstance(t, alias, "127.0.0.1:0").rejected(t)
	other := launchInstance(t, t.TempDir(), "127.0.0.1:0")
	t.Logf("independent data directory: %s", other.url(t))
	other.stop(t, false)
	owner.stop(t, false)
	for _, crash := range []bool{true, false} {
		restarted := launchInstance(t, dir, "127.0.0.1:0")
		t.Logf("reacquired after release: %s; kill=%t", restarted.url(t), crash)
		restarted.stop(t, crash)
		current, err := os.Stat(path)
		body, readErr := os.ReadFile(path)
		if err != nil || readErr != nil || !os.SameFile(original, current) || !bytes.Equal(body, contents) {
			t.Fatalf("lock file was replaced, removed or truncated: %v %v", err, readErr)
		}
	}
}

func TestInstanceRejectsUnsafeFilesBeforeOpeningDatabase(t *testing.T) {
	for _, kind := range []string{"symlink", "directory", "fifo"} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, instanceLockName)
			target := filepath.Join(t.TempDir(), "target")
			if err := os.WriteFile(target, []byte("unchanged"), 0600); err != nil {
				t.Fatal(err)
			}
			var err error
			switch kind {
			case "symlink":
				err = os.Symlink(target, path)
			case "directory":
				err = os.Mkdir(path, 0700)
			case "fifo":
				err = syscall.Mkfifo(path, 0600)
			}
			if err != nil {
				t.Fatal(err)
			}
			p := launchInstance(t, dir, "127.0.0.1:0")
			select {
			case line := <-p.ready:
				t.Fatalf("unsafe lock file accepted: %s", line)
			case <-p.done:
				if p.err == nil || !strings.ContainsFunc(p.stderr.String(), func(r rune) bool { return unicode.Is(unicode.Han, r) }) {
					t.Fatalf("unsafe lock must fail in Chinese: %v %s", p.err, &p.stderr)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("unsafe lock file blocked startup")
			}
			if _, err := os.Stat(filepath.Join(dir, "workspace.db")); !os.IsNotExist(err) {
				t.Fatal("unsafe lock file allowed database initialization")
			}
			if body, err := os.ReadFile(target); err != nil || string(body) != "unchanged" {
				t.Fatal("lock-file target was modified")
			}
		})
	}
}

func TestInstanceDescriptorIsCloseOnExec(t *testing.T) {
	lock, err := lockDataDir(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	flags, _, errno := syscall.Syscall(syscall.SYS_FCNTL, lock.(*instanceLock).file.Fd(), syscall.F_GETFD, 0)
	if errno != 0 || flags&syscall.FD_CLOEXEC == 0 {
		t.Fatalf("child CLIs could inherit the ownership descriptor: %v", errno)
	}
}

func TestRemoteSettingsStartDisabled(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	dir := t.TempDir()
	instance := launchInstance(t, dir, "127.0.0.1:0")
	base := instance.url(t)
	client := &http.Client{Timeout: 2 * time.Second}
	req, err := http.NewRequest("GET", base+"/api/v1/remote", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-CT0X-Settings", "1")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var status struct {
		Enabled *bool             `json:"enabled"`
		Devices []json.RawMessage `json:"devices"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&status); err != nil || resp.StatusCode != 200 || status.Enabled == nil || *status.Enabled || len(status.Devices) != 0 {
		t.Fatalf("remote status on first start: HTTP %d, decode error %v", resp.StatusCode, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "remote")); !os.IsNotExist(err) {
		t.Fatalf("unexpected remote state on first start: %v", err)
	}
	instance.stop(t, false)
}

func TestTeamWorkspaceStartup(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("AW_PROVIDER_ADAPTERS", "")
	root, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"--team-workspace"},
		{"--team-workspace", "--data-dir", filepath.Join(root, "agent-workspace")},
	} {
		if _, err := parseConfig(args, io.Discard); err == nil {
			t.Fatal("未指定专用目录却进入团队模式")
		}
	}
	dir := filepath.Join(t.TempDir(), "team")
	const flag = "--team-workspace"
	const listen = "127.0.0.1:0"
	busy := t.TempDir()
	if err := os.Mkdir(filepath.Join(busy, "remote"), 0700); err != nil {
		t.Fatal(err)
	}
	rejectWorkspaceStart(t, busy, "空目录", flag)
	if _, err := os.Stat(filepath.Join(busy, "workspace.db")); !os.IsNotExist(err) {
		t.Fatal("向非空目录写入了团队数据库")
	}
	open := func(dir string, args ...string) string {
		t.Helper()
		child := launchInstance(t, dir, listen, args...)
		client := &http.Client{Timeout: 3 * time.Second}
		base := child.url(t)
		res, err := client.Get(base + "/api/v1/workspace")
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var workspace struct {
			Name       string `json:"name"`
			TeamHostID string `json:"team_host_id"`
		}
		if res.StatusCode != 200 || json.NewDecoder(res.Body).Decode(&workspace) != nil ||
			(len(args) > 0) != (workspace.Name == "团队工作区" && workspace.TeamHostID != "") {
			t.Fatal("主机没有正确公开工作区身份")
		}
		if workspace.TeamHostID != "" {
			for _, action := range []string{"status", "start"} {
				req, err := http.NewRequest(http.MethodPost, base+"/api/v1/me/browser-device", strings.NewReader(`{"action":"`+action+`"}`))
				if err != nil {
					t.Fatal(err)
				}
				req.Header.Set("Origin", base)
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Idempotency-Key", "team-browser-"+action)
				response, err := client.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				var state struct {
					Running bool
					Reason  string
				}
				decode := json.NewDecoder(response.Body).Decode(&state)
				response.Body.Close()
				if action == "status" && (response.StatusCode != 200 || decode != nil || state.Running || !strings.Contains(state.Reason, "个人主机")) || action == "start" && response.StatusCode != http.StatusForbidden {
					t.Fatalf("团队主机不应开放专用浏览器，操作 %s 返回 %d", action, response.StatusCode)
				}
			}
		}
		child.stop(t, false)
		return workspace.TeamHostID
	}
	host := open(dir, flag)
	rejectWorkspaceStart(t, dir, "--team-workspace")
	if open(dir, flag) != host || open(t.TempDir(), flag) == host {
		t.Fatal("重启后主机身份变化，或多个工作区复用了同一个主机身份")
	}
	personal := t.TempDir()
	if open(personal) != "" {
		t.Fatal("默认启动不应共享个人 Bot")
	}
	rejectWorkspaceStart(t, personal, "个人工作区", flag)
	if open(personal) != "" {
		t.Fatal("拒绝转换后原个人工作区被修改")
	}
}

func rejectWorkspaceStart(t *testing.T, dir, reason string, args ...string) {
	t.Helper()
	child := launchInstance(t, dir, "127.0.0.1:0", args...)
	select {
	case <-child.done:
		if child.err == nil || !strings.Contains(child.stderr.String(), reason) {
			t.Fatalf("启动未按预期被拒绝，期望 %q，得到 %v %s", reason, child.err, &child.stderr)
		}
	case <-child.ready:
		t.Fatal("意外允许切换工作区身份")
	case <-time.After(10 * time.Second):
		t.Fatal("启动没有及时返回")
	}
}

func TestTeamWorkspaceDefaultDirectoryAlias(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	t.Setenv("AW_PROVIDER_ADAPTERS", "")
	for _, tc := range []struct {
		name               string
		existing, varyCase bool
	}{
		{"未创建时使用配置根链接", false, false},
		{"空目录时使用配置根链接", true, false},
		{"未创建时使用大小写别名", false, true},
		{"空目录时使用大小写别名", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			root, err := os.UserConfigDir()
			if err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(root, 0700); err != nil {
				t.Fatal(err)
			}
			personal := filepath.Join(root, "agent-workspace")
			if tc.existing {
				if err := os.Mkdir(personal, 0700); err != nil {
					t.Fatal(err)
				}
			}
			var dir string
			if tc.varyCase {
				if err := os.Mkdir(filepath.Join(root, "Probe"), 0700); err != nil {
					t.Fatal(err)
				}
				if _, err := os.Stat(filepath.Join(root, "probe")); os.IsNotExist(err) {
					t.Skip("当前文件系统区分大小写")
				} else if err != nil {
					t.Fatal(err)
				}
				dir = filepath.Join(root, "Agent-Workspace")
			} else {
				alias := filepath.Join(t.TempDir(), "alias")
				if err := os.Symlink(root, alias); err != nil {
					t.Fatal(err)
				}
				dir = filepath.Join(alias, "agent-workspace")
			}
			rejectWorkspaceStart(t, dir, "默认个人数据目录", "--team-workspace")
			if files, err := os.ReadDir(personal); err != nil && !os.IsNotExist(err) || len(files) != 0 {
				t.Fatalf("默认个人目录被写入或无法检查：%v", err)
			}
		})
	}
}
