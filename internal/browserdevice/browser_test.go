package browserdevice

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestRefuseReplacedDirectory(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	parent, err := os.Stat(root)
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(root, "home")
	profile := filepath.Join(home, "profile")
	if err := os.MkdirAll(profile, 0700); err != nil {
		t.Fatal(err)
	}
	c := &chrome{home: home, parent: parent}
	c.identity, _ = os.Stat(home)
	c.profile, _ = os.Stat(profile)
	if !c.safe() {
		t.Fatal("fresh directory rejected")
	}
	if err := os.Rename(profile, home+"/old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(home+"/old", profile); err != nil {
		t.Fatal(err)
	}
	if c.safe() {
		t.Fatal("followed a replacement profile")
	}
}

type testPage struct {
	*page
	ctx context.Context
	t   *testing.T
}

func (p testPage) run(expr string) bool {
	p.t.Helper()
	var result struct{ Result struct{ Value bool } }
	err := p.call(p.ctx, p.session, "Runtime.evaluate", map[string]any{"expression": expr, "returnByValue": true, "awaitPromise": true}, &result)
	return err == nil && result.Result.Value
}

func (p testPage) wait(expr string) {
	p.t.Helper()
	for !p.run(expr) {
		select {
		case <-time.After(50 * time.Millisecond):
		case <-p.ctx.Done():
			p.t.Fatal("fixture did not become ready")
		}
	}
}

func (p testPage) approve(h *Host, in domain.BrowserReview, action string) (domain.BrowserApproval, error) {
	p.t.Helper()
	revision, _ := h.Status()
	return p.confirm(h, in.Bot, action, func() (domain.BrowserApproval, error) { return h.Confirm(p.ctx, revision, in) })
}

func (p testPage) confirm(h *Host, recipientName, action string, request func() (domain.BrowserApproval, error)) (domain.BrowserApproval, error) {
	p.t.Helper()
	type outcome struct {
		g   domain.BrowserApproval
		err error
	}
	result := make(chan outcome, 1)
	go func() {
		g, err := request()
		result <- outcome{g, err}
	}()
	clicked := false
	for {
		select {
		case r := <-result:
			if !clicked {
				p.t.Fatalf("no confirmation panel for %s: %v", recipientName, r.err)
			}
			return r.g, r.err
		case <-p.ctx.Done():
			p.t.Fatal("timed out confirming")
		case <-time.After(90 * time.Millisecond):
			if clicked {
				continue
			}
			var panel *page
			p.pages.Range(func(_, v any) bool {
				x := v.(*page)
				if x.TargetID != p.TargetID {
					panel = x
					return false
				}
				return true
			})
			if panel == nil {
				continue
			}
			opener := testPage{panel, p.ctx, p.t}
			recipient, _ := json.Marshal(recipientName)
			if !opener.run("document.querySelector('dd')?.textContent === " + string(recipient)) {
				continue
			}
			if dir := os.Getenv("AW_BROWSER_TEST_EVIDENCE"); dir != "" && strings.Contains(recipientName, " · ") {
				var shot struct{ Data string }
				if err := p.call(p.ctx, panel.session, "Page.captureScreenshot", map[string]any{"format": "png", "captureBeyondViewport": true}, &shot); err != nil {
					p.t.Fatal(err)
				}
				raw, err := base64.StdEncoding.DecodeString(shot.Data)
				if err != nil || len(raw) == 0 {
					p.t.Fatal("missing controlled browser screenshot")
				}
				if err := os.MkdirAll(dir, 0700); err != nil {
					p.t.Fatal(err)
				}
				name, _, _ := strings.Cut(recipientName, " · ")
				if name != "甲" && name != "乙" {
					p.t.Fatal("unknown fixture recipient")
				}
				if err := os.WriteFile(filepath.Join(dir, "consent-"+name+".png"), raw, 0600); err != nil {
					p.t.Fatal(err)
				}
			}
			if !opener.run("document.getElementById('approve').click(); true") {
				p.t.Fatal("dispatch click")
			}
			if action == "revoke" {
				h.Revoke(false)
				clicked = true
				continue
			}
			if err := p.call(p.ctx, panel.session, "Page.bringToFront", nil, nil); err != nil {
				p.t.Fatal(err)
			}
			var pos struct {
				Result struct{ Value struct{ X, Y float64 } }
			}
			expr := "(() => { const b=document.getElementById('" + action + "'); b.scrollIntoView(); const r=b.getBoundingClientRect(); return {x:r.x+r.width/2,y:r.y+r.height/2} })()"
			if err := p.call(p.ctx, panel.session, "Runtime.evaluate", map[string]any{"expression": expr, "returnByValue": true}, &pos); err != nil {
				p.t.Fatal(err)
			}
			for _, kind := range []string{"mousePressed", "mouseReleased"} {
				if err := p.call(p.ctx, panel.session, "Input.dispatchMouseEvent", map[string]any{"type": kind, "x": pos.Result.Value.X, "y": pos.Result.Value.Y, "button": "left", "clickCount": 1}, nil); err != nil {
					p.t.Fatal(err)
				}
			}
			clicked = true
		}
	}
}

func TestChromePrivateSelection(t *testing.T) {
	base := os.Getenv("AW_BROWSER_TEST_DIR")
	if base == "" {
		t.Skip("requires a dedicated Chrome test directory and a desktop session")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	var login, reads, anonymous atomic.Int32
	session := rand.Text()
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Connection", "close")
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html;charset=utf-8")
			fmt.Fprint(w, `<!doctype html><link rel="icon" href="data:,"><p id="text">未登录</p><form><p id="password">密码</p></form><p style="opacity:0" id="hidden">不可见</p><script>
const original = window.getSelection.bind(window); window.getSelection = () => null;
function pick(id) { const range=document.createRange(); range.selectNodeContents(document.getElementById(id).firstChild); const s=original(); s.removeAllRanges(); s.addRange(range); return true }
async function refresh() { const response=await fetch('/version'); document.getElementById('text').textContent=await response.text(); return response.ok }
</script>`)
		case "/login":
			if !login.CompareAndSwap(0, 1) {
				w.WriteHeader(409)
				return
			}
			http.SetCookie(w, &http.Cookie{Name: "test", Value: session, Path: "/version", HttpOnly: true, SameSite: http.SameSiteStrictMode})
		case "/logout":
			http.SetCookie(w, &http.Cookie{Name: "test", Value: "", Path: "/version", HttpOnly: true, MaxAge: -1})
		case "/version":
			cookie, err := r.Cookie("test")
			if err != nil || cookie.Value != session {
				anonymous.Add(1)
				w.WriteHeader(403)
				return
			}
			fmt.Fprintf(w, "模拟库存 %d", reads.Add(1))
		default:
			w.WriteHeader(404)
		}
	}))
	defer site.Close()
	dir, err := os.MkdirTemp(base, "test-browser-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	h := &Host{}
	args := []string{"--use-mock-keychain", "--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1", "--proxy-server=" + site.URL, "--proxy-bypass-list=127.0.0.1", "--disable-quic"}
	if err := h.start(ctx, dir, info, args); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.Revoke(true) })
	var targets struct{ TargetInfos []target }
	c := h.browser
	if err := c.call(ctx, "", "Target.getTargets", nil, &targets); err != nil {
		t.Fatal(err)
	}
	var first target
	for _, x := range targets.TargetInfos {
		if x.Type == "page" {
			first = x
			break
		}
	}
	if first.TargetID == "" {
		t.Fatal("no dedicated tab")
	}
	tab, err := c.attach(ctx, first)
	if err != nil {
		t.Fatal(err)
	}
	defer tab.close()
	p := testPage{tab, ctx, t}
	if err := p.call(ctx, p.session, "Page.navigate", map[string]string{"url": site.URL}, nil); err != nil {
		t.Fatal(err)
	}
	p.wait("document.querySelector('#text') !== null")
	if p.run("refresh()") || !p.run("fetch('/login').then(r=>r.ok)") || !p.run("refresh()") {
		t.Fatal("controlled login failed")
	}
	firstReview := domain.BrowserReview{Bot: "甲", Chat: "库存", Model: "受控本地模型", Message: "仅核对变化"}
	second := domain.BrowserReview{Bot: "乙", Chat: "其他私聊", Model: "受控本地模型", Message: "读取新库存"}
	for _, id := range []string{"password", "hidden"} {
		if !p.run("pick('" + id + "')") {
			t.Fatal("select fixture")
		}
		if _, err := c.selected(ctx); !errors.Is(err, domain.PreconditionFailed) {
			t.Fatalf("shared %s", id)
		}
	}
	if !p.run("pick('text')") {
		t.Fatal("select")
	}
	workspace := p.workspace(h, dir)
	workspace.read(t, p, h, "甲", "模拟库存 1")
	g, err := p.approve(h, firstReview, "approve")
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	got := []string{}
	send := func(text string, permit domain.BrowserPermit) error {
		return permit(func() error { got = append(got, text); return nil })
	}
	if g.Dispatch(ctx, send) != nil || g.Dispatch(ctx, send) == nil {
		t.Fatal("single-use delivery failed")
	}
	old, err := p.approve(h, second, "approve")
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	if !p.run("refresh()") || !p.run("pick('text')") || old.Dispatch(ctx, send) == nil {
		t.Fatal("stale preview accepted")
	}
	workspace.read(t, p, h, "乙", "模拟库存 2")
	updated, err := p.approve(h, second, "approve")
	if err != nil {
		t.Fatal(err)
	}
	defer updated.Close()
	if updated.Dispatch(ctx, send) != nil {
		t.Fatal("second delivery failed")
	}
	if len(got) != 2 || got[0] != "模拟库存 1" || got[1] != "模拟库存 2" || login.Load() != 1 || reads.Load() != 2 || anonymous.Load() != 1 {
		t.Fatal("unexpected session or content")
	}
	if _, err := p.approve(h, second, "deny"); !errors.Is(err, domain.Forbidden) {
		t.Fatal("rejection bypassed")
	}
	if _, err := p.approve(h, second, "revoke"); err == nil {
		t.Fatal("revoke during consent bypassed")
	}
	revoked, err := p.approve(h, second, "approve")
	if err != nil {
		t.Fatal(err)
	}
	defer revoked.Close()
	if revoked.Dispatch(ctx, func(text string, permit domain.BrowserPermit) error {
		h.Revoke(false)
		return send(text, permit)
	}) == nil {
		t.Fatal("revoke before dispatch bypassed")
	}
	moved, err := p.approve(h, second, "approve")
	if err != nil {
		t.Fatal(err)
	}
	defer moved.Close()
	if moved.Dispatch(ctx, func(text string, permit domain.BrowserPermit) error {
		if !p.run("history.pushState({},'', '/other');true") {
			t.Fatal("failed to navigate")
		}
		return send(text, permit)
	}) == nil {
		t.Fatal("navigation bypassed")
	}
	another, err := p.approve(h, second, "approve")
	if err != nil {
		t.Fatal(err)
	}
	defer another.Close()
	if err := c.call(ctx, p.session, "Runtime.evaluate", map[string]any{
		"expression": "globalThis.extra=window.open('/','_blank'); Boolean(globalThis.extra)", "returnByValue": true, "userGesture": true,
	}, nil); err != nil {
		t.Fatal(err)
	}
	p.wait("!!globalThis.extra && globalThis.extra.location.pathname === '/' && globalThis.extra.document.readyState === 'complete'")
	if _, err := c.selected(ctx); !errors.Is(err, multiplePages) {
		t.Fatal("shared while multiple pages open", err)
	}
	if !p.run("globalThis.extra.close();true") {
		t.Fatal("failed to close fixture tab")
	}
	p.wait("globalThis.extra.closed && !document.hidden")
	if another.Dispatch(ctx, send) == nil {
		t.Fatal("approval survived another window in this session")
	}
	if !p.run("pick('text')") {
		t.Fatal("reselect after closing extra tab")
	}
	logout, err := p.approve(h, second, "approve")
	if err != nil {
		t.Fatal(err)
	}
	defer logout.Close()
	if !p.run("fetch('/logout', {method:'POST'}).then(r => r.ok)") || logout.Dispatch(ctx, send) == nil || p.run("refresh()") || anonymous.Load() != 2 {
		t.Fatal("approved input survived logout")
	}
	if !p.run("document.getElementById('text').textContent='普通公开数据';pick('text')") {
		t.Fatal("fixture selection")
	}
	unsafe, err := p.approve(h, second, "approve")
	if err != nil {
		t.Fatal(err)
	}
	defer unsafe.Close()
	touched := false
	if unsafe.Dispatch(ctx, func(text string, permit domain.BrowserPermit) error {
		if err := os.Chmod(filepath.Join(c.home, "profile"), 0755); err != nil {
			t.Fatal(err)
		}
		touched = true
		return send(text, permit)
	}) == nil || !touched || len(got) != 2 {
		t.Fatal("unsafe profile reached the handoff")
	}

	if revision, err := h.Status(); revision != "" || err == nil {
		t.Fatal("unsafe profile still in use")
	}
	select {
	case <-c.done:
	default:
		t.Fatal("unsafe browser still running")
	}
	t.Log("登录 1 次，两个独立请求交付不同版本。拒绝、撤销、重复领取、换页、新窗口、退出登录和过期预览均未投递，配置失去私密性时主机已关闭原进程。")
}
