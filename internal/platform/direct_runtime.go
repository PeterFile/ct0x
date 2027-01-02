package platform

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"agentworkspace/internal/domain"
)

type directStream struct {
	turnEvents
	notified     bool
	process      domain.ProcessIdentity
	accepted     time.Time
	native       string
	text         strings.Builder
	phase        domain.LivePhase
	tool         domain.LiveToolActivity
	toolKey      string
	token        string
	planningTool *domain.LiveToolActivity
	toolsCropped bool
}

func (stream *directStream) snapshot(a domain.DirectActivity) domain.DirectActivity {
	stream.mu.Lock()
	defer stream.mu.Unlock()
	a.Phase = stream.phase
	if stream.toolKey != "" {
		tool := stream.tool
		a.Tool = &tool
	}
	a.Text = stream.visibleText()
	return a
}

func (stream *directStream) visibleText() string {
	text := strings.ReplaceAll(stream.text.String(), stream.token, "[已脱敏]")
	for n := min(len(text), len(stream.token)-1); n > 0; n-- {
		if strings.HasSuffix(text, stream.token[:n]) {
			text = text[:len(text)-n]
			break
		}
	}
	return text
}

func directToolStep(tool *domain.ProviderToolActivity) domain.LiveToolActivity {
	step := domain.LiveToolActivity{Kind: domain.LiveTool}
	switch tool.Kind {
	case domain.LiveRead, domain.LiveWrite, domain.LiveEdit, domain.LiveCommand, domain.LiveConnector:
		step.Kind = tool.Kind
	}
	switch tool.State {
	case domain.LiveToolPending, domain.LiveToolRunning, domain.LiveToolSucceeded, domain.LiveToolFailed:
		step.State = tool.State
	}
	return step
}

func (stream *directStream) observe(a *domain.ProviderActivity, showText bool) {
	if tool := a.Tool; tool != nil {
		if tool.Key == "" || len(tool.Key) > 256 {
			return
		}
		switch tool.State {
		case domain.LiveToolPending, domain.LiveToolRunning:
			stream.phase, stream.toolKey = domain.LiveWorking, tool.Key
			stream.tool = directToolStep(tool)
			if tool.Operation.Valid() {
				stream.tool.Operation = tool.Operation
			}
		case domain.LiveToolSucceeded, domain.LiveToolFailed:
			if stream.toolKey == tool.Key {
				stream.toolKey = ""
			}
		}
		return
	}
	switch a.Phase {
	case domain.LiveWorking:
		stream.phase = a.Phase
		return
	case domain.LiveThinking, domain.LiveAwaitingReceipt, domain.LiveCheckingReceipt:
		stream.phase, stream.toolKey = a.Phase, ""
		return
	case domain.LiveResponding:
	case "":
		if a.Text == "" && !a.ReplaceText {
			return
		}
	default:
		return
	}
	stream.phase, stream.toolKey = domain.LiveResponding, ""
	if !showText {
		return
	}
	if a.ReplaceText {
		stream.text.Reset()
	}
	if stream.text.Len()+len(a.Text) <= maxChatMessageBytes {
		stream.text.WriteString(a.Text)
	}
}

func (s *Service) executeDirect(ctx context.Context, j directJob) {
	p, err := s.prepareDirect(ctx, &j)
	if p.workspace != nil {
		defer p.workspace.Close()
	}
	receipt := domain.ExecutionReceipt{State: domain.RunNotStarted}
	stream := &directStream{turnEvents: turnEvents{sessionReason: p.next.reason}, token: j.turn.ClaimToken}
	if err == nil {
		if !j.chat.Handoff {
			s.directStreams.Store(j.turn.ID, stream)
			defer s.directStreams.Delete(j.turn.ID)
		}
		runCtx, cancel := s.directRunContext(ctx, j)
		if !j.chat.Handoff && j.turn.Greeting == nil && j.turn.BrowserRead == nil && !p.action.planning() && (len(j.bot.Tools) == 0 || slices.Contains(j.bot.Tools, domain.ToolProposeTaskDecision)) {
			p.req.SystemPrompt += " Use a native prompt if the user must decide. Explain each option's impact and wait for the answer."
			p.req.OpenQuestion = func(ctx context.Context, in domain.NativeQuestion) (domain.NativePrompt, error) {
				if stream.accepted.IsZero() || stream.native == "" || stream.native != in.NativeSessionID {
					return domain.NativePrompt{}, domain.PreconditionFailed
				}
				return s.openDirectQuestion(ctx, runCtx, j, p, stream, in)
			}
		}
		if j.relay != nil {
			err = s.read(runCtx, func(r domain.Reader) error {
				_, err := s.currentDirectAdmission(runCtx, r, j)
				return err
			})
		}
		if err != nil {
			cancel()
		} else {
			run := j.node.Transport.Run
			if j.turn.BrowserRead != nil {
				run = func(ctx context.Context, _ domain.RunRequest, emit func(domain.ProviderEvent) error) (domain.ExecutionReceipt, error) {
					return s.runBrowser(ctx, j, p, emit)
				}
			}
			receipt, err = stream.execute(runCtx, cancel, run, p.req, func(e domain.ProviderEvent) error {
				if runCtx.Err() != nil {
					return domain.PreconditionFailed
				}
				return s.directEvent(runCtx, j, p, stream, e)
			})
		}
		if stream.planningTool != nil && len(receipt.Tools) == 0 {
			receipt.Tools = []domain.LiveToolActivity{*stream.planningTool}
			receipt.ToolsCropped = receipt.ToolsCropped || stream.toolsCropped
		}
	}
	save, stop := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer stop()
	proof := ordinaryKernelExit{process: stream.process}
	if proof.process.PID > 1 {
		state, inspectErr := j.node.Transport.Inspect(save, j.route.ProviderID, proof.process)
		proof.absent = inspectErr == nil && state == domain.ProcessAbsent
		if inspectErr == nil && state == domain.ProcessMatching && err == nil && receipt.State == domain.RunSucceeded &&
			j.node.ID == s.defaultNode && !j.chat.Handoff && j.turn.BrowserRead == nil && !p.req.SingleUse && !p.req.OrdinaryKernel {
			if inspector, ok := j.node.Transport.(domain.SessionProcessInspector); ok {
				proof.discard = inspector.ParkedSession(p.req, receipt)
			}
		}
	}
	if j.relayFile() && receipt.State == domain.RunSucceeded {
		p.file = s.collectRelayFile(save, j, p, proof, receipt, err)
	}
	if err := s.finishDirect(save, j, p, proof, receipt, err); err != nil {
		freeze, done := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer done()
		if err := s.finishDirect(freeze, j, p, proof, domain.ExecutionReceipt{State: domain.RunUnknown}, domain.Internal); err != nil {
			slog.Error("私聊回执未能落盘，需核对原执行", "turn_id", j.turn.ID)
		}
	}
}

func (s *Service) directEvent(ctx context.Context, j directJob, p directPlan, stream *directStream, e domain.ProviderEvent) error {
	if j.relayFile() && !allowRelayFileEvent(e) {
		return domain.PreconditionFailed
	}
	if j.turn.BrowserRead != nil && (e.NativeSessionID != "" || e.Activity != nil) || e.NativeWorker != nil || e.WorktreeVolumeLease != nil || e.Selection != (domain.ProviderSelection{}) && e.Selection != j.status.Selection() ||
		strings.Contains(e.NativeSessionID, j.turn.ClaimToken) {
		return domain.PreconditionFailed
	}
	if e.Process != nil {
		if stream.process.PID != 0 || e.Selection != j.status.Selection() {
			return domain.PreconditionFailed
		}
		if err := checkLaunchProcess(ctx, j.node, j.route.ProviderID, j.boot, e); err != nil {
			return err
		}
		stream.process = *e.Process
		if !j.chat.Handoff && j.turn.Greeting == nil && j.turn.BrowserRead == nil {
			p.docs = s.checkBotDocuments(ctx, directRef(j.chat))
		}
	} else if stream.process.PID == 0 {
		return domain.PreconditionFailed
	}
	if e.Process != nil || e.AcceptedAt != nil {
		if err := s.update(ctx, func(tx domain.Transaction, events *[]domain.Event) error {
			t, err := j.current(tx)
			if err != nil {
				return err
			}
			if e.Process != nil {
				if err := s.checkDirectWork(tx, j, p); err != nil {
					return err
				}
				if !stoppedBeforeLaunch(t.Turn) {
					return domain.PreconditionFailed
				}
				if err := p.roster.check(tx, domain.Scope{}, j.chat.BotID); err != nil {
					return err
				}
				_, next, err := s.directSession(ctx, tx, j, p)
				if err != nil {
					return err
				}
				if next != p.next {
					return domain.PreconditionFailed
				}
				t.Process = *e.Process
			} else if stream.process != t.Process {
				return domain.PreconditionFailed
			}
			if e.AcceptedAt != nil {
				if e.AcceptedAt.IsZero() || t.AcceptedAt != nil && (!t.AcceptedAt.Equal(*e.AcceptedAt) || t.AcceptedNativeID != e.NativeSessionID) ||
					p.req.NativeSessionID != "" && e.NativeSessionID != "" && p.req.NativeSessionID != e.NativeSessionID {
					return domain.PreconditionFailed
				}
				t.State, t.AcceptedAt, t.AcceptedNativeID = domain.RunRunning, e.AcceptedAt, e.NativeSessionID
			}
			t.UpdatedAt = now()
			emit(events, domain.EventDirectChat, domain.Scope{}, t.ChatID)
			return tx.UpdateDirectTurn(t, j.turn.ClaimToken)
		}); err != nil {
			return err
		}
		if e.AcceptedAt != nil {
			stream.accepted, stream.native = *e.AcceptedAt, e.NativeSessionID
			if j.chat.Handoff {
				return s.read(ctx, func(r domain.Reader) error {
					_, err := s.currentDirectAdmission(ctx, r, j)
					return err
				})
			}
		}
	}
	if p.action.planning() && e.Activity != nil && e.Activity.Tool != nil {
		if stream.planningTool == nil {
			step := directToolStep(e.Activity.Tool)
			step.Index = 1
			step.Uncertain = step.State != domain.LiveToolSucceeded && step.State != domain.LiveToolFailed
			stream.planningTool = &step
		} else {
			stream.toolsCropped = true
		}
	}
	if a := e.Activity; a != nil && !a.Delegated && a.SubareaID == "" && a.AttemptID == "" {
		stream.observe(a, p.action.kind == "")
		if !stream.notified && !j.chat.Handoff && (stream.toolKey != "" || strings.TrimSpace(stream.visibleText()) != "") {
			stream.notified = true
			s.events.Publish(domain.Event{Type: domain.EventDirectChat, EntityID: j.chat.ID, At: now()})
		}
	}
	return nil
}

func directResult(t domain.DirectTurn, j directJob, p directPlan, proof ordinaryKernelExit, r domain.ExecutionReceipt, runErr error) (domain.RunState, string) {
	const uncertain = "未取得可核验的完整回执，执行结果待核对"
	if r.State == domain.RunNotStarted && t.AcceptedAt == nil && r.AcceptedAt == nil && r.Usage == nil && r.FirstCallUsage == nil &&
		r.Accounting == nil && len(r.UsageCalls) == 0 && len(r.Tools) == 0 && !r.ToolsCropped && len(r.Phases) == 0 && !r.PhasesCropped &&
		(stoppedBeforeLaunch(t.Turn) && (r.Process.PID == 0 || proof.absent && proof.process == r.Process) || ordinaryKernelTerminal(t.Turn, proof, &r)) {
		if j.turn.BrowserRead != nil {
			return domain.RunNotStarted, browserReason(runErr)
		}
		if p.req.CWD == "" && runErr == branchCheckoutFailed {
			return domain.RunNotStarted, branchCheckoutFailed.Message
		}
		if runErr == staleBotRoster {
			return domain.RunNotStarted, "私聊未启动，Bot 的公开资料已变化"
		}
		return domain.RunNotStarted, "私聊未启动，请核对执行环境、账号和 Bot 设置"
	}
	if !proof.absent && !(proof.discard != nil && r.State == domain.RunSucceeded) || proof.process != t.Process || t.Process != r.Process || r.BoundaryEnforcement != domain.BoundaryEnforced ||
		r.NativeWorker != nil || r.WorktreeVolumeLease != nil || r.WorktreeVolumeLaunchStopped != nil ||
		r.Provider != nil && r.Provider.Selection != j.status.Selection() ||
		(t.AcceptedAt == nil) != (r.AcceptedAt == nil) || t.AcceptedAt != nil && !t.AcceptedAt.Equal(*r.AcceptedAt) ||
		t.AcceptedNativeID != "" && t.AcceptedNativeID != r.NativeSessionID {
		return domain.RunUnknown, uncertain
	}
	switch r.State {
	case domain.RunSucceeded:
		if runErr != nil || r.Provider == nil || r.AcceptedAt == nil || r.FinishedAt == nil || r.FinishedAt.Before(*r.AcceptedAt) ||
			r.Provider.ObservedAt.IsZero() || r.Provider.Outcome != "" && r.Provider.Outcome != domain.ModelResponse ||
			p.req.NativeSessionID != "" && p.req.NativeSessionID != r.NativeSessionID ||
			strings.TrimSpace(r.Text) == "" || !utf8.ValidString(r.Text) || len(r.Text) > maxChatMessageBytes {
			return domain.RunUnknown, uncertain
		}
		if p.action.kind != "" && (j.turn.BrowserRead != nil || t.BrowserRead != nil || j.turn.Origin != domain.DirectLocalInput ||
			t.Origin != domain.DirectLocalInput || r.Provider.Outcome != domain.ModelResponse || r.Interruption != "" || r.WriteEvidence == domain.WriteInputNotSent ||
			p.action.planning() && (len(r.Tools) != 0 || r.ToolsCropped)) {
			return domain.RunUnknown, uncertain
		}
		if j.relayFile() && !relayFileResponse(r) {
			return domain.RunUnknown, uncertain
		}
		return domain.RunSucceeded, ""
	case domain.RunFailed, domain.RunTruncated:
		if r.Interruption.Message() != "" {
			return domain.RunFailed, r.Interruption.Message()
		}
		if r.Provider != nil && r.Provider.Outcome.Exhausted() {
			return domain.RunFailed, "当前账号额度不足，请等待重置或调整账号设置"
		}
		return domain.RunFailed, "本轮私聊执行失败，请核对 Agent 状态"
	case domain.RunAborted:
		return domain.RunAborted, "本轮私聊已中断"
	}
	return domain.RunUnknown, uncertain
}

func (s *Service) finishDirect(ctx context.Context, j directJob, p directPlan, proof ordinaryKernelExit, receipt domain.ExecutionReceipt, runErr error) error {
	receipt.Text = strings.ReplaceAll(receipt.Text, j.turn.ClaimToken, "[已脱敏]")
	receipt.Reason, receipt.BoundaryReason = "", ""
	raw, err := json.Marshal(receipt)
	if err != nil || strings.Contains(string(raw), j.turn.ClaimToken) {
		receipt = domain.ExecutionReceipt{State: domain.RunUnknown}
	}
	var created []domain.Bot
	var delivered bool
	err = s.update(ctx, func(tx domain.Transaction, events *[]domain.Event) error {
		t, err := j.current(tx)
		if err != nil {
			return err
		}
		t.State, t.Reason = directResult(t, j, p, proof, receipt, runErr)
		t.UpdatedAt = now()
		if proof.absent && proof.process == t.Process && t.Process == receipt.Process {
			t.ProcessExitedAt = &t.UpdatedAt
		}
		if t.State == domain.RunSucceeded {
			c, err := s.activeDirectChat(tx, t.ChatID)
			if err != nil || c.Session != j.chat.Session || directRef(c) != directRef(j.chat) || !j.sameBranchWorktree(c) {
				t.State, t.Reason = domain.RunUnknown, "私聊身份已变更，执行结果待核对"
			} else if j.checkout.Path != "" && s.admitBranchWorktree(ctx, tx, c, &j.directAdmission) != nil {
				t.State, t.Reason = domain.RunUnknown, "仓库授权或分支工作树已变化，执行结果待核对"
			}
		}
		if t.State == domain.RunSucceeded && j.relayFile() && p.file.Digest == "" {
			t.State, t.Reason = domain.RunFailed, "未取得获批文件，接力已停止"
		}
		if t.State == domain.RunSucceeded && j.chat.Handoff {
			if _, err := s.currentDirectAdmission(ctx, tx, j); err != nil {
				t.State, t.Reason = domain.RunFailed, "交接授权或执行配置已变化，未转发结果"
			} else if text := publicHandoffText(receipt.Text); text == "" {
				t.State, t.Reason = domain.RunFailed, "交接结果包含私有链接，未转发结果"
			} else {
				receipt.Text = text
			}
		}
		if t.State == domain.RunSucceeded {
			message := quotedMessage(t.Scope, j.chat.BotID, domain.SourceMember, receipt.Text, domain.Message{})
			message.DirectChatID = t.ChatID
			var plan *domain.DirectTeamPlan
			var routine *domain.DirectRoutine
			if j.turn.BrowserRead == nil && t.BrowserRead == nil && j.turn.Origin == domain.DirectLocalInput && t.Origin == domain.DirectLocalInput {
				if p.action.kind == planRoutine || p.action.routine.Action == "suggest" {
					routine = s.routineReply(ctx, tx, j, p.action, receipt, &message)
				} else if p.action.kind != "" && p.action.kind != planSkill {
					plan, created, err = s.applyDirectAction(tx, events, j, p.action, &message)
					if err != nil {
						return err
					}
				}
			}
			if _, err := tx.InsertDirectMessage(message); err != nil {
				return err
			}
			if plan != nil && len(created) > 0 {
				if err := recordDirectBotParts(tx, message, teamCreatedParts(plan.Bots)...); err != nil {
					return err
				}
			}
			if plan != nil {
				if err := tx.InsertDirectTeamPlan(*plan); err != nil {
					return err
				}
			}
			if routine != nil {
				if err := tx.InsertDirectRoutine(*routine); err != nil {
					return err
				}
			}
			t.ReplyMessageID = message.ID
			delivered = true
			if err := tx.RecordDirectMemory(t.ID, p.references); err != nil {
				return err
			}
		}
		if t.State != domain.RunUnknown {
			session := domain.DirectSession{ID: newID(), Generation: t.Generation + 1}
			if t.State == domain.RunNotStarted && proof.process.PID == 0 && p.req.NativeSessionID != "" &&
				t.SessionID == j.chat.Session.ID && t.Generation == j.chat.Session.Generation {
				session = j.chat.Session
			} else if !j.chat.Handoff && t.State == domain.RunSucceeded && t.BrowserRead == nil && !p.req.SingleUse && j.status.Capabilities.Resume && receipt.NativeSessionID != "" {
				session = domain.DirectSession{ID: t.SessionID, Generation: t.Generation, Revision: p.next.revision,
					NativeID: receipt.NativeSessionID, Delivered: t.ContextThrough, BotRosterJSON: p.roster.encode(),
					SkillSentMask: p.skillMask}
			}
			session.Sandboxed = j.chat.Session.Sandboxed
			if err := tx.SaveDirectSession(t.ChatID, j.chat.Session, session); err != nil {
				return err
			}
			if result := receipt.Provider; result != nil && result.Selection == j.status.Selection() && (t.ProcessExitedAt != nil || proof.discard != nil && t.State == domain.RunSucceeded) {
				result.Trust = ""
				if t.AcceptedAt != nil && receipt.BoundaryEnforcement == domain.BoundaryEnforced {
					result.Trust = domain.TrustedLocal
					if p.req.OrdinaryKernel || t.BrowserRead != nil {
						result.Trust = domain.OSKernelSandbox
					}
				}
				if result.Outcome.Exhausted() && (t.State == domain.RunNotStarted || t.State == domain.RunFailed) {
					limit := domain.RouteLimit{Outcome: result.Outcome, ObservedAt: t.UpdatedAt, ResetsAt: result.ResetsAt}
					if err := tx.RecordRouteLimit(j.route, t.ID, limit); err != nil {
						return err
					}
				}
				caps := domain.AdapterCapabilities{Usage: receipt.Usage != nil || receipt.FirstCallUsage != nil,
					Resume:        t.State == domain.RunSucceeded && p.req.NativeSessionID != "",
					ContextWindow: t.State == domain.RunSucceeded && receipt.ContextWindow != nil}
				observed := *result
				if t.BrowserRead != nil {
					observed.Trust = ""
				}
				if err := observeProvider(tx, events, observed, caps); err != nil {
					return err
				}
			}
		}
		if receipt.Process != t.Process || receipt.Provider != nil && receipt.Provider.Selection != j.status.Selection() {
			receipt = domain.ExecutionReceipt{State: t.State}
		}
		receipt.Text, receipt.Reason = "", t.Reason
		if t.State == domain.RunSucceeded && j.relay != nil {
			t.Receipt = &receipt
			if err := commitDirectOutcome(tx, events, t); err != nil {
				return err
			}
			return s.advanceRelay(ctx, tx, events, j, t, p.file)
		}
		t.Receipt = &receipt
		return saveDirectOutcome(tx, events, t)
	})
	if proof.discard != nil && (err != nil || !delivered) {
		proof.discard()
	}
	if err == nil && len(created) > 0 {
		s.ensureBotDocuments(ctx, created, true)
	}
	return err
}

func (s *Service) recoverDirect(ctx context.Context) error {
	active, err := view(ctx, s, func(r domain.Reader) ([]domain.DirectTurn, error) { return r.ActiveDirectTurns() })
	if err != nil {
		return err
	}
	for _, t := range active {
		previouslyUnknown := t.State == domain.RunUnknown
		if previouslyUnknown && t.ProcessExitedAt != nil {
			continue
		}
		t.UpdatedAt = now()
		if stoppedBeforeLaunch(t.Turn) {
			t.State, t.Reason = domain.RunNotStarted, "服务重启，私聊尚未启动"
		} else {
			if !previouslyUnknown {
				t.State, t.Reason = domain.RunUnknown, "服务重启，上一轮私聊结果待核对"
			}
			c, err := view(ctx, s, func(r domain.Reader) (domain.DirectChat, error) { return s.activeDirectChat(r, t.ChatID) })
			if err == nil && s.directExitConfirmed(ctx, c, t) {
				t.ProcessExitedAt = &t.UpdatedAt
			}
		}
		if previouslyUnknown && t.ProcessExitedAt == nil {
			continue
		}
		if err := s.update(ctx, func(tx domain.Transaction, events *[]domain.Event) error {
			return saveDirectOutcome(tx, events, t)
		}); err != nil && !errors.Is(err, domain.PreconditionFailed) {
			return err
		}
	}
	return nil
}
