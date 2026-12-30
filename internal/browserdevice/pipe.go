package browserdevice

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"agentworkspace/internal/domain"
)

var unavailable = domain.Problem{Code: domain.Unavailable, Message: "专用浏览器不可用，请在有图形界面的本机安装 Chrome 后重试"}
var changed = domain.Problem{Code: domain.PreconditionFailed, Message: "专用浏览器、页面或选区已变化，请重新选择并确认"}

func executable() (string, error) {
	if runtime.GOOS != "darwin" {
		return "", domain.BrowserPlatformUnsupported
	}
	path := "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"
	info, err := os.Lstat(path)
	real, resolveErr := filepath.EvalSymlinks(path)
	if err != nil || resolveErr != nil || real != path || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 || info.Mode().Perm()&0002 != 0 {
		return "", unavailable
	}
	return path, nil
}

type chrome struct {
	home                      string
	parent, identity, profile os.FileInfo
	cmd                       *exec.Cmd
	input                     *os.File
	done                      chan struct{}
	replies                   chan reply
	serial                    chan struct{}
	seq                       int
	pages                     sync.Map
	stopped                   atomic.Bool
}

type reply struct {
	ID                int
	Method, SessionID string
	Result, Error     json.RawMessage
	Params            struct {
		TargetInfo target
		TargetID   string
	}
}

func privateDir(path string, identity os.FileInfo) bool {
	info, err := os.Lstat(path)
	return err == nil && info.IsDir() && info.Mode().Perm()&0077 == 0 && os.SameFile(info, identity)
}

func (c *chrome) safe() bool {
	parent := filepath.Dir(c.home)
	info, err := os.Lstat(parent)
	real, resolveErr := filepath.EvalSymlinks(parent)
	return err == nil && resolveErr == nil && real == parent && os.SameFile(info, c.parent) &&
		privateDir(c.home, c.identity) && privateDir(filepath.Join(c.home, "profile"), c.profile)
}

func (c *chrome) alive() bool {
	select {
	case <-c.done:
		return false
	default:
		return c.safe()
	}
}

func launch(ctx context.Context, dir string, parent os.FileInfo, extra []string) (*chrome, error) {
	path, err := executable()
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, unavailable
	}
	started := false
	defer func() {
		if !started {
			_ = root.Close()
		}
	}()
	info, err := root.Stat(".")
	real, resolveErr := filepath.EvalSymlinks(dir)
	if err != nil || resolveErr != nil || real != dir || !os.SameFile(info, parent) {
		return nil, changed
	}
	home, err := os.MkdirTemp(dir, "private-browser-")
	if err != nil {
		return nil, unavailable
	}
	c := &chrome{home: home, parent: parent, serial: make(chan struct{}, 1), done: make(chan struct{}), replies: make(chan reply)}
	c.identity, err = root.Lstat(filepath.Base(home))
	if err != nil || !privateDir(home, c.identity) {
		return nil, changed
	}
	defer func() {
		if !started && privateDir(home, c.identity) {
			_ = root.RemoveAll(filepath.Base(home))
		}
	}()
	profile := filepath.Join(home, "profile")
	if err := root.Mkdir(filepath.Join(filepath.Base(home), "profile"), 0700); err != nil {
		return nil, unavailable
	}
	c.profile, err = os.Lstat(profile)
	if err != nil || !c.safe() {
		return nil, changed
	}
	read, write, err := os.Pipe()
	if err != nil {
		return nil, unavailable
	}
	defer read.Close()
	output, response, err := os.Pipe()
	if err != nil {
		write.Close()
		return nil, unavailable
	}
	defer response.Close()
	args := []string{"--user-data-dir=" + profile, "--remote-debugging-pipe", "--incognito", "--disable-extensions",
		"--disable-background-networking", "--disable-default-apps", "--disable-component-update", "--disable-sync",
		"--disable-breakpad", "--disable-crash-reporter", "--no-first-run", "--no-default-browser-check"}
	args = append(args, extra...)
	cmd := exec.Command(path, append(args, "about:blank")...)
	cmd.Dir, cmd.Env = home, []string{"HOME=" + home, "TMPDIR=" + home, "PATH=/usr/bin:/bin"}
	cmd.ExtraFiles = []*os.File{read, response}
	if err := cmd.Start(); err != nil {
		write.Close()
		output.Close()
		return nil, unavailable
	}
	started = true
	c.input, c.cmd = write, cmd
	go c.receive(output)
	go func() {
		defer root.Close()
		_ = cmd.Wait()
		c.stopped.Store(true)
		_ = write.Close()
		_ = output.Close()
		if c.safe() {
			_ = root.RemoveAll(filepath.Base(home))
		}
		close(c.done)
	}()
	if c.call(ctx, "", "Browser.getVersion", nil, nil) != nil || c.call(ctx, "", "Target.setDiscoverTargets", map[string]bool{"discover": true}, nil) != nil || !c.alive() {
		c.close()
		return nil, unavailable
	}
	return c, nil
}

func (c *chrome) receive(r io.Reader) {
	defer close(c.replies)
	defer c.stopped.Store(true)
	scanner := bufio.NewScanner(r)
	scanner.Buffer(nil, 4<<20)
	scanner.Split(func(b []byte, end bool) (int, []byte, error) {
		if n := bytes.IndexByte(b, 0); n >= 0 {
			return n + 1, b[:n], nil
		}
		if end && len(b) > 0 {
			return 0, nil, io.ErrUnexpectedEOF
		}
		return 0, nil, nil
	})
	for scanner.Scan() {
		var result reply
		if json.Unmarshal(scanner.Bytes(), &result) != nil {
			break
		}
		if result.ID != 0 {
			select {
			case c.replies <- result:
			case <-c.done:
				return
			}
		} else if result.Method == "Target.targetCreated" && result.Params.TargetInfo.Type == "page" || result.Method == "Target.targetDestroyed" || result.Method == "Target.targetCrashed" {
			created := result.Params.TargetInfo
			c.pages.Range(func(_, v any) bool {
				p := v.(*page)
				if p.TargetID == result.Params.TargetID || created.TargetID != "" && p.BrowserContextID == created.BrowserContextID && p.TargetID != created.TargetID {
					p.moved.Store(true)
				}
				return true
			})
		} else if result.Method == "Inspector.detached" || result.Method == "Inspector.targetCrashed" || result.Method == "Runtime.bindingCalled" || result.Method == "Page.frameNavigated" || result.Method == "Page.navigatedWithinDocument" || result.Method == "Page.frameStartedNavigating" {
			if p, ok := c.pages.Load(result.SessionID); ok {
				p.(*page).moved.Store(true)
			}
		}
	}
	_ = c.cmd.Process.Kill()
}

func (c *chrome) call(parent context.Context, session, method string, args, dest any) error {
	ctx, cancel := context.WithTimeout(parent, 12*time.Second)
	defer cancel()
	select {
	case c.serial <- struct{}{}:
		defer func() { <-c.serial }()
	case <-ctx.Done():
		return changed
	case <-c.done:
		return changed
	}
	c.seq++
	body := map[string]any{"id": c.seq, "method": method}
	if args != nil {
		body["params"] = args
	}
	if session != "" {
		body["sessionId"] = session
	}
	frame, err := json.Marshal(body)
	deadline, _ := ctx.Deadline()
	if err != nil || c.input.SetWriteDeadline(deadline) != nil || ctx.Err() != nil {
		return changed
	}
	if _, err = c.input.Write(append(frame, 0)); err != nil {
		return changed
	}
	for {
		select {
		case packet, ok := <-c.replies:
			if !ok {
				return changed
			}
			if packet.ID != c.seq {
				continue
			}
			if len(packet.Error) != 0 || (dest != nil && json.Unmarshal(packet.Result, dest) != nil) {
				return changed
			}
			return nil
		case <-ctx.Done():
			return changed
		case <-c.done:
			return changed
		}
	}
}

func (c *chrome) close() {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = c.call(ctx, "", "Browser.close", nil, nil)
	select {
	case <-c.done:
	case <-ctx.Done():
		_ = c.cmd.Process.Kill()
		<-c.done
	}
}
