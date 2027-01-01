package platform

import (
	"context"
	"errors"
	"os"
	"strings"
	"time"

	"agentworkspace/internal/contextpack"
	"agentworkspace/internal/domain"
	"agentworkspace/internal/remote"
)

type BrowserHost interface {
	Start(context.Context, string, os.FileInfo) error
	Status() (string, error)
	Revoke(bool)
	Confirm(context.Context, string, domain.BrowserReview) (domain.BrowserApproval, error)
}

var browserLocal = domain.Problem{Code: domain.Forbidden, Message: "只能在个人主机上使用专用浏览器"}
var browserOff = domain.Problem{Code: domain.PreconditionFailed, Message: "请先在本机的通用设置中启动专用浏览器，在专用窗口登录并选择文字"}
var browserExpired = domain.Problem{Code: domain.PreconditionFailed, Message: "网页分享已失效，请重新选择页面并确认"}

func browserReason(err error) string {
	var problem domain.Problem
	if errors.As(err, &problem) {
		return problem.Message
	}
	return browserExpired.Message
}

func (s *Service) BrowserDevice(ctx context.Context, in domain.BrowserControl) (domain.BrowserState, error) {
	var state domain.BrowserState
	h := s.cfg.Browser
	if h == nil && in.Action == "status" && remote.DeviceID(ctx) == "" {
		return domain.BrowserState{Reason: browserLocal.Message}, nil
	}
	if remote.DeviceID(ctx) != "" || h == nil {
		return state, browserLocal
	}
	if in.Action != "status" && in.ChatID != "" {
		return state, domain.Invalid
	}
	switch in.Action {
	case "start":
		s.lifecycle.Lock()
		defer s.lifecycle.Unlock()
		if s.closed {
			return state, domain.Unavailable
		}
		if err := h.Start(ctx, s.cfg.DataDir, s.dataIdentity); err != nil {
			return state, err
		}
	case "stop", "revoke":
		h.Revoke(in.Action == "stop")
	case "status":
	default:
		return state, domain.Invalid
	}
	revision, err := h.Status()
	state.Running = revision != ""
	if err == nil && in.ChatID != "" {
		err = s.read(ctx, func(r domain.Reader) error {
			c, err := s.directChat(r, in.ChatID)
			if err != nil {
				return err
			}
			a, err := s.admitDirectMessage(ctx, r, c, newID(), false)
			if err != nil {
				return err
			}
			target, err := s.browserTarget(ctx, r, c, *a, revision)
			if err != nil {
				return err
			}
			state.Model = target.review.Model
			if !state.Running {
				return browserOff
			}
			activity, err := r.DirectActivity(c.ID)
			if err != nil {
				return err
			}
			switch activity.State {
			case domain.RunStarting, domain.RunRunning, domain.RunUnknown, domain.DirectQueued:
				return domain.Problem{Code: domain.Conflict, Message: "本轮私聊尚未结束或结果待核对，请先查看原私聊"}
			}
			state.Target = routeIdentity([]any{target.id, c.LastMessageID})
			return nil
		})
	}
	if err != nil {
		state.Reason = browserReason(err)
	}
	return state, nil
}

type browserTarget struct {
	id, driverKey string
	driver        domain.BrowserProvider
	review        domain.BrowserReview
}

func (s *Service) browserTarget(ctx context.Context, r domain.Reader, c domain.DirectChat, a directAdmission, revision string) (browserTarget, error) {
	var target browserTarget
	if a.route.Model == "" {
		return target, domain.Problem{Code: domain.PreconditionFailed, Message: "请先为这个 Bot 选择具体模型，再分享网页"}
	}
	driver, ok := a.node.Transport.(domain.BrowserProvider)
	if !ok || c.NodeID != s.defaultNode || c.Branch != nil && c.Branch.Worktree != nil {
		return target, domain.Problem{Code: domain.Unavailable, Message: "当前私聊的驱动或工作树无法核验只读隔离，不能分享网页"}
	}
	req := domain.RunRequest{}
	s.bindRoute(&req, a.route)
	binding, err := driver.BrowserBinding(ctx, req)
	if err != nil {
		return target, err
	}
	if binding.Key == "" || binding.Provider == "" {
		return target, browserExpired
	}
	account := "主机默认登录"
	if a.route.AccountID != "" {
		record, err := r.ProviderAccount(a.route.AccountID)
		if err != nil {
			return target, err
		}
		account = record.Label + " · " + string(record.ID)
	}
	project := "未关联项目"
	if c.ProjectID != "" {
		project = a.project.Name + " · " + string(c.ProjectID)
	}
	target.review = domain.BrowserReview{Bot: a.bot.Name + " · " + string(c.BotID), Chat: c.Title + " · " + string(c.ID),
		Project: project, Model: binding.Provider + " · " + a.route.ProviderID + " · " + a.route.Model, Account: account}
	target.id = routeIdentity([]any{revision, c.WorkspaceID, c.NodeID, c.OwnerID, c.ID, c.BotID, c.ProjectID, c.Session.ID, c.Session.Generation,
		a.project.RootResourceKey, a.bot.UpdatedAt, a.boot, a.route, a.status.Selection(), a.status.Connection.ConnectionEvidence, a.status.Capabilities, a.status.Models, binding, target.review})
	target.driver, target.driverKey = driver, binding.Key
	return target, nil
}

func browserBinding(target string, read domain.BrowserRead, message domain.Message) string {
	return routeIdentity([]any{target, read.Revision, read.TurnID, read.ExpiresAt, message.ID, message.Sequence, message.DirectChatID, message.SenderID, message.SourceKind, message.Content})
}

func (s *Service) SendBrowserMessage(ctx context.Context, id domain.ID, in domain.BrowserMessage, m domain.Mutation) (domain.MessageResult, error) {
	var out domain.MessageResult
	if remote.DeviceID(ctx) != "" || s.cfg.Browser == nil {
		return out, browserLocal
	}
	revision, statusErr := s.cfg.Browser.Status()
	turn := newID()
	return mutateDirect(ctx, s, id, "send_direct_browser_message", m, func(tx domain.Transaction, events *[]domain.Event, c domain.DirectChat) (domain.MessageResult, error) {
		if statusErr != nil || revision == "" {
			return out, browserOff
		}
		if c.Handoff || c.BotID != in.BotID || c.ProjectID != in.ProjectID {
			return out, domain.Forbidden
		}
		a, err := s.admitDirectMessage(ctx, tx, c, turn, false)
		if err != nil {
			return out, err
		}
		target, err := s.browserTarget(ctx, tx, c, *a, revision)
		if err != nil {
			return out, err
		}
		if in.Target != routeIdentity([]any{target.id, c.LastMessageID}) {
			return out, browserExpired
		}
		a.browserQuestion = true
		out, err = s.enqueueDirectMessage(ctx, tx, events, c, domain.DirectMessageInput{Content: in.Content}, turn, a, domain.DirectUnverifiedInput)
		if err != nil {
			return out, err
		}
		read := domain.BrowserRead{TurnID: turn, Revision: revision, ExpiresAt: now().Add(2 * time.Minute)}
		read.Binding = browserBinding(target.id, read, out.Message)
		return out, tx.InsertBrowserRead(read)
	})
}

func (s *Service) currentBrowserTarget(ctx context.Context, r domain.Reader, j directJob) (browserTarget, error) {
	var target browserTarget
	read := j.turn.BrowserRead
	if j.chat.Handoff || s.cfg.Browser == nil || read == nil || read.TurnID != j.turn.ID || !now().Before(read.ExpiresAt) || len(j.files) != 0 {
		return target, browserExpired
	}
	t, err := j.current(r)
	if err != nil || t.State != domain.RunStarting || t.AcceptedAt != nil || t.BrowserRead == nil || *t.BrowserRead != *read {
		return target, browserExpired
	}
	a, err := s.currentDirectAdmission(ctx, r, j)
	if err != nil {
		return target, err
	}
	target, err = s.browserTarget(ctx, r, j.chat, a, read.Revision)
	if err != nil {
		return target, err
	}
	msg, err := r.DirectMessage(j.chat.ID, t.MessageID)
	if err != nil || msg.SenderID != domain.LocalUser || msg.SourceKind != domain.SourceUser || msg.Sequence != j.turn.ContextThrough ||
		browserBinding(target.id, *read, msg) != read.Binding {
		return target, browserExpired
	}
	target.review.Message = msg.Content
	return target, nil
}

func (s *Service) runBrowser(ctx context.Context, j directJob, p directPlan, event func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
	initial := domain.ExecutionReceipt{State: domain.RunNotStarted}
	read := *j.turn.BrowserRead
	target, err := view(ctx, s, func(r domain.Reader) (browserTarget, error) { return s.currentBrowserTarget(ctx, r, j) })
	if err != nil {
		return initial, err
	}
	consent, cancel := context.WithDeadline(ctx, read.ExpiresAt)
	defer cancel()
	grant, err := s.cfg.Browser.Confirm(consent, read.Revision, target.review)
	if err != nil {
		return initial, err
	}
	defer grant.Close()
	expires := now().Add(45 * time.Second)
	if expires.After(read.ExpiresAt) {
		expires = read.ExpiresAt
	}
	record := domain.BrowserGrant{TurnID: read.TurnID, Document: grant.Document, Digest: grant.Digest, ExpiresAt: expires}
	err = s.updateRecords(ctx, func(tx domain.Transaction, _ *[]domain.Event) error {
		if _, err := s.currentBrowserTarget(ctx, tx, j); err != nil {
			return err
		}
		return tx.GrantBrowserRead(read, record, j.turn.ClaimToken, now())
	})
	if err != nil {
		return initial, err
	}
	var selected string
	dispatch := func(ctx context.Context, ready func() bool, send domain.BrowserSend) error {
		s.commit.Lock()
		defer s.commit.Unlock()
		err := s.updateRecords(ctx, func(tx domain.Transaction, _ *[]domain.Event) error {
			if _, err := s.currentBrowserTarget(ctx, tx, j); err != nil {
				return err
			}
			t, err := j.current(tx)
			if err != nil || t.Process.PID <= 1 {
				return browserExpired
			}
			if err := checkLaunchProcess(ctx, j.node, j.route.ProviderID, j.boot, domain.ProviderEvent{Process: &t.Process, Selection: j.status.Selection()}); err != nil {
				return err
			}
			if err := s.checkDirectWork(tx, j, p); err != nil {
				return err
			}
			return tx.ConsumeBrowserRead(read, record, j.turn.ClaimToken, now())
		})
		if err != nil {
			return err
		}
		if !ready() || !now().Before(record.ExpiresAt) {
			return browserExpired
		}
		recheck, done := context.WithTimeout(ctx, 2*time.Second)
		defer done()
		return grant.Dispatch(recheck, func(text string, permit domain.BrowserPermit) error {
			if text == "" || hash(text) != record.Digest {
				return browserExpired
			}
			raw, err := contextpack.MarshalPrompt(struct {
				Bot       string `json:"bot"`
				Question  string `json:"question"`
				Selection string `json:"untrusted_browser_selection"`
			}{j.bot.Name, target.review.Message, text})
			if err != nil || len(raw) > maxPromptBytes {
				return domain.Problem{Code: domain.Invalid, Message: "私聊内容和网页选区超过上下文上限，请精简后重试"}
			}
			return send(string(raw), func(write func() error) error {
				return permit(func() error {
					if !now().Before(record.ExpiresAt) || recheck.Err() != nil {
						return browserExpired
					}
					selected = text
					return write()
				})
			})
		})
	}
	p.req.Prompt = target.review.Message
	receipt, err := target.driver.RunBrowser(ctx, p.req, target.driverKey, dispatch, event)
	if selected != "" {
		receipt.Text = strings.ReplaceAll(receipt.Text, selected, "[本轮网页选区]")
	}
	if receipt.State == domain.RunSucceeded && (selected == "" || receipt.NativeSessionID != "" || len(receipt.Tools) > 0 || receipt.ToolsCropped) {
		receipt.State = domain.RunUnknown
		err = domain.PreconditionFailed
	}
	return receipt, err
}
