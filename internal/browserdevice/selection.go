package browserdevice

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"agentworkspace/internal/domain"
)

var noSelection = domain.Problem{Code: domain.PreconditionFailed, Message: "请在专用浏览器中只选中一段可见正文（最多 500 字），避开表单、链接和敏感信息"}
var multiplePages = domain.Problem{Code: domain.PreconditionFailed, Message: "分享前请关闭专用浏览器中的其他标签页和窗口，只保留要分享的页面"}
var denied = domain.Problem{Code: domain.Forbidden, Message: "已取消本轮网页分享，未向模型发送选区"}

type target struct {
	TargetID, BrowserContextID, Type string
}

type page struct {
	*chrome
	target
	session  string
	observer int
	moved    atomic.Bool
}

func (c *chrome) attach(ctx context.Context, t target) (*page, error) {
	var attached struct{ SessionID string }
	if err := c.call(ctx, "", "Target.attachToTarget", map[string]any{"targetId": t.TargetID, "flatten": true}, &attached); err != nil || attached.SessionID == "" {
		return nil, changed
	}
	p := &page{chrome: c, target: t, session: attached.SessionID}
	c.pages.Store(p.session, p)
	if err := c.call(ctx, p.session, "Page.enable", nil, nil); err != nil {
		p.close()
		return nil, err
	}
	return p, nil
}

func (p *page) close() {
	p.pages.Delete(p.session)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if p.observer != 0 {
		var stopped bool
		_ = p.evaluate(ctx, p.observer, "globalThis.stopObserving?.(); true", &stopped)
	}
	_ = p.call(ctx, "", "Target.detachFromTarget", map[string]string{"sessionId": p.session}, nil)
}

type frame struct {
	ID, LoaderID, URL string
}

func (p *page) frame(ctx context.Context) (frame, error) {
	var tree struct{ FrameTree struct{ Frame frame } }
	if err := p.call(ctx, p.session, "Page.getFrameTree", nil, &tree); err != nil || p.moved.Load() {
		return frame{}, changed
	}
	f := tree.FrameTree.Frame
	if f.ID == "" || f.LoaderID == "" {
		return frame{}, changed
	}
	return f, nil
}

func (p *page) world(ctx context.Context, f frame) (int, error) {
	var w struct{ ExecutionContextID int }
	if err := p.call(ctx, p.session, "Page.createIsolatedWorld", map[string]any{"frameId": f.ID, "worldName": rand.Text()}, &w); err != nil || w.ExecutionContextID == 0 {
		return 0, changed
	}
	return w.ExecutionContextID, nil
}

func (p *page) evaluate(ctx context.Context, world int, expr string, out any) error {
	var value struct {
		Result struct{ Value json.RawMessage }
	}
	args := map[string]any{"expression": expr, "returnByValue": true, "silent": true, "allowUnsafeEvalBlockedByCSP": false}
	if world != 0 {
		args["contextId"] = world
	}
	if err := p.call(ctx, p.session, "Runtime.evaluate", args, &value); err != nil || p.moved.Load() || len(value.Result.Value) == 0 || json.Unmarshal(value.Result.Value, out) != nil {
		return changed
	}
	return nil
}

type selection struct {
	*page
	document     frame
	world        int
	origin, text string
}

func (p *page) selectText(ctx context.Context) (*selection, error) {
	f, err := p.frame(ctx)
	if err != nil {
		return nil, err
	}
	u, err := url.Parse(f.URL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil {
		return nil, noSelection
	}
	world, err := p.world(ctx, f)
	if err != nil {
		return nil, err
	}
	if err := p.call(ctx, p.session, "Runtime.addBinding", map[string]any{"name": "ct0xSelectionChanged", "executionContextId": world}, nil); err != nil {
		return nil, changed
	}
	p.observer = world
	s := &selection{page: p, document: f, world: world, origin: u.Scheme + "://" + u.Host}
	if p.evaluate(ctx, world, observe+capture, &s.text) != nil || s.text == "" {
		return nil, noSelection
	}
	if next, err := p.frame(ctx); err != nil || next != f {
		return nil, changed
	}
	return s, nil
}

func (s *selection) current(ctx context.Context) bool {
	var text string
	if s.evaluate(ctx, s.world, capture, &text) != nil || text != s.text {
		return false
	}
	f, err := s.frame(ctx)
	return err == nil && f == s.document && s.alive()
}

func (c *chrome) onlyPage(ctx context.Context) (target, error) {
	var list struct{ TargetInfos []target }
	if err := c.call(ctx, "", "Target.getTargets", nil, &list); err != nil {
		return target{}, err
	}
	var chosen target
	for _, t := range list.TargetInfos {
		if t.Type != "page" {
			continue
		}
		if chosen.TargetID != "" {
			return target{}, multiplePages
		}
		chosen = t
	}
	if chosen.TargetID == "" || chosen.BrowserContextID == "" {
		return target{}, noSelection
	}
	return chosen, nil
}

func (c *chrome) selected(ctx context.Context) (*selection, error) {
	chosen, err := c.onlyPage(ctx)
	if err != nil {
		return nil, err
	}
	p, err := c.attach(ctx, chosen)
	if err != nil {
		return nil, err
	}
	if latest, err := c.onlyPage(ctx); err != nil || latest != chosen {
		p.close()
		return nil, changed
	}
	selected, err := p.selectText(ctx)
	if err != nil {
		p.close()
		return nil, err
	}
	return selected, nil
}

const observe = `
globalThis.validSelection = true;
{
 const lifetime = new AbortController()
 if (typeof globalThis.ct0xSelectionChanged !== 'function') throw new Error()
 const invalidate = () => {
   if (globalThis.validSelection) globalThis.ct0xSelectionChanged('')
   globalThis.validSelection = false
 }
 const opts = {capture:true,signal:lifetime.signal}
 for (const name of ['pagehide', 'storage', 'submit', 'beforeinput', 'selectionchange']) addEventListener(name, invalidate, opts)
 document.addEventListener('visibilitychange', () => { if (document.hidden) invalidate() }, opts)
 const resources = new PerformanceObserver(invalidate)
 resources.observe({type:'resource'})
 const changes = new MutationObserver(invalidate)
 changes.observe(document, {childList:true, characterData:true, subtree:true})
 globalThis.selectionChanged = () => !globalThis.validSelection || !!resources.takeRecords().length || !!changes.takeRecords().length
 globalThis.stopObserving = () => { invalidate(); lifetime.abort(); resources.disconnect(); changes.disconnect() }
}
`

const capture = `(() => {
 if (globalThis.selectionChanged?.() !== false || window !== top || document.hidden) return ''
 const blocked = 'form,input,textarea,select,button,a,[contenteditable],[role=textbox],[hidden],[inert],[aria-hidden=true],[data-sensitive]'
 if (document.activeElement?.closest('form,input,textarea,select,[contenteditable],iframe')) return ''
 const s = getSelection()
 if (!s || s.isCollapsed || s.rangeCount !== 1) return ''
 const r = s.getRangeAt(0)
 const n = r.startContainer
 if (n !== r.endContainer || n.nodeType !== Node.TEXT_NODE || n.getRootNode() !== document) return ''
 const e = n.parentElement
 if (!e || e.closest(blocked) || !e.checkVisibility({opacityProperty:true,visibilityProperty:true,contentVisibilityAuto:true})) return ''
 const style = getComputedStyle(e)
 if (style.color === 'rgba(0, 0, 0, 0)' || style.webkitTextFillColor === 'rgba(0, 0, 0, 0)' || parseFloat(style.fontSize) < 1) return ''
 const rects = r.getClientRects()
 if (!rects.length) return ''
 for (const box of rects) {
   if (!box.width || !box.height || box.left < 0 || box.top < 0 || box.right > innerWidth || box.bottom > innerHeight) return ''
   for (const ratio of [.05,.5,.95]) {
     if (document.elementFromPoint(box.left + box.width*ratio, box.top+box.height/2) !== e) return ''
   }
 }
 const text = s.toString().trim()
 if (!text || [...text].length > 500 || !e.innerText.includes(text)) return ''
 if (/验证码|口令|密码|私钥|密钥|令牌|授权码|password|secret|bearer|token|https?:|[\u0000-\u0008\u000b\u000c\u000e-\u001f\u200b-\u200f\u202a-\u202e\u2066-\u2069]/iu.test(text.normalize('NFKC'))) return ''
 return text
})()`

func (s *selection) confirm(ctx context.Context, in domain.BrowserReview) error {
	var group struct{ BrowserContextID string }
	if s.call(ctx, "", "Target.createBrowserContext", map[string]bool{"disposeOnDetach": true}, &group) != nil || group.BrowserContextID == "" || group.BrowserContextID == s.BrowserContextID {
		return changed
	}
	defer func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), time.Second*2)
		defer cancel()
		_ = s.call(closeCtx, "", "Target.disposeBrowserContext", map[string]string{"browserContextId": group.BrowserContextID}, nil)
	}()
	var panel target
	if err := s.call(ctx, "", "Target.createTarget", map[string]any{"url": "about:blank", "browserContextId": group.BrowserContextID, "newWindow": true, "width": 580, "height": 720}, &panel); err != nil {
		return changed
	}
	panel.BrowserContextID = group.BrowserContextID
	p, err := s.attach(ctx, panel)
	if err != nil {
		return err
	}
	defer p.close()
	f, err := p.frame(ctx)
	if err != nil || f.URL != "about:blank" {
		return changed
	}
	world, err := p.world(ctx, f)
	if err != nil {
		return err
	}
	if err := p.call(ctx, p.session, "Page.setDocumentContent", map[string]string{"frameId": f.ID, "html": confirmation}, nil); err != nil {
		return err
	}
	values, err := json.Marshal([]string{in.Bot, in.Chat, in.Project, in.Model, in.Account, in.Message, s.origin, s.text})
	if err != nil {
		return changed
	}
	var ok bool
	if p.evaluate(ctx, world, strings.Replace(panelScript, "VALUES", string(values), 1), &ok) != nil || !ok {
		return changed
	}
	tick := time.NewTicker(180 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return changed
		case <-tick.C:
			var action string
			if p.evaluate(ctx, world, "globalThis.decision", &action) != nil {
				return denied
			}
			switch action {
			case "approve":
				latest, err := p.frame(ctx)
				if err != nil || latest != f {
					return changed
				}
				return nil
			case "":
			default:
				return denied
			}
		}
	}
}

const confirmation = `<!doctype html><html lang="zh-CN"><meta charset="utf-8">
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'">
<title>ct0x · 主机确认</title>
<style>
:root{color-scheme:light dark;font:15px/1.55 system-ui}body{margin:26px auto;padding:0 22px;max-width:560px}
h1{font-size:21px}dl{display:grid;grid-template-columns:auto 1fr;gap:8px 14px}
dt{opacity:.75}dd{margin:0;white-space:pre-wrap;overflow-wrap:anywhere;unicode-bidi:plaintext}
dd:last-child{background:color-mix(in srgb, currentColor 8%, transparent);padding:10px;border-radius:8px}
p{font-size:14px}footer{display:flex;gap:12px;justify-content:end}
button{font:inherit;border:1px solid #929292;border-radius:8px;padding:8px 14px;cursor:pointer}
#approve{background:#166147;border-color:#166147;color:white}
</style>
<h1>仅向本轮私聊分享选中文字？</h1>
<dl><dt>接收 Bot</dt><dd></dd><dt>私聊</dt><dd></dd><dt>项目</dt><dd></dd>
<dt>提供商与模型</dt><dd></dd><dt>执行账号</dt><dd></dd><dt>你的消息</dt><dd></dd>
<dt>页面来源</dt><dd></dd><dt>分享选区</dt><dd></dd></dl>
<p>请在两分钟内确认。批准后最多保留 45 秒。请核对来源和每个字，确认没有个人资料、凭据或不应外发的内容。模型只会收到 Bot 名称、本轮问题和选区，不会收到聊天历史、记忆、技能或项目文件。答复会保存在私聊中，可能引用选区，获准查看私聊的配对设备也能看到。发送后无法撤回。</p>
<footer><button id="deny">拒绝</button><button id="approve">仅批准本轮</button></footer></html>`

const panelScript = `(() => {
 if (top !== window || opener !== null || location.href !== 'about:blank') return false
 const fields = document.querySelectorAll('dd')
 const values = VALUES
 if (fields.length !== values.length) return false
 fields.forEach((field,i) => { field.textContent = values[i] })
 globalThis.decision = ''
 document.addEventListener('click', event => {
   if (event.isTrusted && document.hasFocus() && !document.hidden && !globalThis.decision && event.target.tagName === 'BUTTON') {
     globalThis.decision = event.target.id
   }
 })
 return true
})()`
