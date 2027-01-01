package provider

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/proc"
)

const codexClientName = "agent_workspace"

func codexHistory(root string, session domain.ID) string {
	return filepath.Join(root, "codex-sessions", fmt.Sprintf("%x", sha256.Sum256([]byte(session))), "sessions")
}

var codexProfileLinks = []string{"auth.json", "AGENTS.md", "AGENTS.override.md", "rules", "agents", "skills", "hooks.json", "hooks", "prompts", "requirements.toml", "plugins", "vendor_imports"}

func codexCommand(path, dir, root string, req domain.RunRequest) (*exec.Cmd, error) {
	source := req.AccountHome
	if source == "" {
		source = hostDir("CODEX_HOME", ".codex")
	}
	if err := snapshotProfile(source, dir, "config.toml", codexProfileLinks...); err != nil {
		return nil, err
	}
	history := codexHistory(root, req.SessionID)
	if err := os.MkdirAll(history, 0700); err != nil {
		return nil, err
	}
	if err := os.Symlink(history, filepath.Join(dir, "sessions")); err != nil {
		return nil, err
	}

	cmd := exec.Command(path, codexAppServerArgs(req)...)
	cmd.Dir = req.CWD
	if req.AccountID != "" {
		cmd.Env = cleanProcessEnv(append(namedEnvironment(dir), "CODEX_HOME="+dir), req.CWD)
	} else {
		cmd.Env = cleanProcessEnv(append(cmd.Environ(), "PATH="+proc.UserPath(), "CODEX_HOME="+dir), req.CWD)
		cmd.Env = slices.DeleteFunc(cmd.Env, func(entry string) bool {
			return strings.HasPrefix(entry, "CODEX_INTERNAL_ORIGINATOR_OVERRIDE=")
		})
	}
	return cmd, nil
}

func codexAppServerArgs(req domain.RunRequest) []string {
	var args []string
	if req.AccountID != "" {
		args = append(args, "-c", `cli_auth_credentials_store="file"`)
	}
	if req.OpenQuestion != nil {
		args = append(args, "-c", "features.default_mode_request_user_input=true")
	}
	return append(args, "app-server", "--listen", "stdio://")
}

type codexFrame struct {
	ID                    json.RawMessage
	Method                string
	Error, Result, Params json.RawMessage
}

func (f codexFrame) matchesID(id int) bool {
	return string(f.ID) == strconv.Itoa(id)
}

type codexProtocol struct {
	w                    *wire
	id                   int
	thread, previousTurn string
	model                string
	total                codexReading
	catalog              [32]byte

	steering  *turnSteering
	interrupt <-chan struct{}
	endTurn   func()
}

func (c *codexProtocol) call(method string, params any, consume func(codexFrame) error) (json.RawMessage, error) {
	frame, err := c.callResponse(method, params, consume)
	if err != nil {
		return nil, err
	}
	if len(frame.Error) != 0 || len(frame.Result) == 0 {
		return nil, protocolError
	}
	return frame.Result, nil
}

func (c *codexProtocol) callResponse(method string, params any, consume func(codexFrame) error) (codexFrame, error) {
	c.id++
	if err := c.w.send(map[string]any{"id": c.id, "method": method, "params": params}); err != nil {
		return codexFrame{}, err
	}
	return c.readResponse(consume)
}

func (c *codexProtocol) readResponse(consume func(codexFrame) error) (codexFrame, error) {
	for {
		var frame codexFrame
		if err := c.w.read(&frame); err != nil {
			return codexFrame{}, err
		}
		if frame.Method != "" {
			if frame.ID != nil {
				if err := c.rejectRequest(frame.ID); err != nil {
					return codexFrame{}, err
				}
			} else if consume != nil {
				if err := consume(frame); err != nil {
					return codexFrame{}, err
				}
			}
			continue
		}
		if frame.matchesID(c.id) {
			return frame, nil
		}
	}
}

func (c *codexProtocol) initialize() error {
	data, err := c.call("initialize", map[string]any{
		"clientInfo":   map[string]any{"name": codexClientName, "version": "1"},
		"capabilities": map[string]bool{"experimentalApi": true},
	}, nil)
	var result struct{ UserAgent string }
	if err != nil || json.Unmarshal(data, &result) != nil || result.UserAgent == "" {
		return protocolError
	}
	return c.w.send(map[string]any{"method": "initialized"})
}

type codexUsage struct {
	InputTokens, CachedInputTokens, OutputTokens *int64
	CacheWriteInputTokens                        *int64
}

func (u *codexUsage) observation() *domain.Usage {
	if u == nil || u.InputTokens == nil || u.CachedInputTokens == nil || u.OutputTokens == nil ||
		*u.InputTokens < 0 || *u.CachedInputTokens < 0 || *u.CachedInputTokens > *u.InputTokens || *u.OutputTokens < 0 {
		return nil
	}
	return &domain.Usage{InputTokens: *u.InputTokens, CacheReadTokens: *u.CachedInputTokens, OutputTokens: *u.OutputTokens}
}

type codexTurn struct {
	ID, Status string
	Items      []codexItem
	Error      *struct{ CodexErrorInfo json.RawMessage }
}
type codexItem struct {
	ID, Type, Text, Status string
	Command, CWD           string
	Tool, Server           string
	Arguments              json.RawMessage
	Summary                []string
	Success                *bool
	Error                  json.RawMessage
	CommandActions         []struct{ Type, Path string }
	Changes                []struct{ Path string }
	ExitCode               *int
}
type codexTurnEvents struct {
	thread, turn      string
	permissionFailure string
	staleApproval     bool
	commands          map[string]commandOperation
	commandReceipts   codexCommandReceipts
	approvalIDs       map[string][sha256.Size]byte
	reasoningDeltas   map[string]bool
	terminal          *codexTurn
	compacted         bool
	items             map[string]string
	text              []string
	meter             codexMeter
	activity          activitySink
	agentItem         string
	window            codexContextWindow
	modelRerouted     bool
}

type codexEvent struct {
	ThreadID, TurnID, ResponseID string
	ItemID, Delta                string
	Turn                         *codexTurn
	Item                         codexItem
	TokenUsage                   codexTokenUsage
	Usage                        *codexUsage
}

func usageDelta(total, prior *domain.Usage) *domain.Usage {
	if total == nil || prior == nil || total.InputTokens < prior.InputTokens ||
		total.CacheReadTokens < prior.CacheReadTokens || total.OutputTokens < prior.OutputTokens {
		return nil
	}
	delta := domain.Usage{InputTokens: total.InputTokens - prior.InputTokens,
		CacheReadTokens: total.CacheReadTokens - prior.CacheReadTokens, OutputTokens: total.OutputTokens - prior.OutputTokens}
	if delta == (domain.Usage{}) || delta.CacheReadTokens > delta.InputTokens {
		return nil
	}
	return &delta
}

func (t *codexTurnEvents) captureBaseline(frame codexFrame) error {
	if frame.Method != "thread/tokenUsage/updated" {
		return nil
	}
	var e codexEvent
	if err := json.Unmarshal(frame.Params, &e); err != nil {
		return protocolError
	}
	if e.ThreadID == t.thread && nativeID.MatchString(e.TurnID) {
		t.meter.resume(e.TokenUsage.Total)
	}
	return nil
}

func (t *codexTurnEvents) consume(frame codexFrame) error {
	if isCodexRawFunction(frame) {
		return t.observeRawCommand(frame.Params)
	}
	transient := codexActivityFrame(frame.Method)
	switch frame.Method {
	case "turn/started", "item/completed", "turn/completed", "thread/tokenUsage/updated", "rawResponse/completed", "model/rerouted":
	default:
		if !transient || t.activity.event == nil && frame.Method != "item/started" {
			return nil
		}
	}
	var e codexEvent
	if json.Unmarshal(frame.Params, &e) != nil {
		if transient {
			return nil
		}
		return protocolError
	}
	if e.ThreadID != t.thread {
		return nil
	}
	if e.Turn != nil {
		e.TurnID = e.Turn.ID
	}
	if !nativeID.MatchString(e.TurnID) {
		if transient {
			return nil
		}
		return protocolError
	}
	if frame.Method == "turn/started" {
		if t.turn == "" {
			if e.Turn == nil || e.Turn.Status != "inProgress" {
				return protocolError
			}
			t.turn = e.TurnID
		}
		return nil
	}
	if e.TurnID != t.turn {
		if frame.Method == "thread/tokenUsage/updated" {
			t.meter.resume(e.TokenUsage.Total)
		}
		return nil
	}
	if e.Item.Type == "commandExecution" && nativeID.MatchString(e.Item.ID) {
		if frame.Method == "item/started" || frame.Method == "item/completed" {
			t.commandReceipts.structured(e.Item)
		}
		if frame.Method == "item/started" && e.Item.Status == "inProgress" {
			if t.commands == nil {
				t.commands = make(map[string]commandOperation)
			}
			if len(t.commands) < 256 {
				if _, exists := t.commands[e.Item.ID]; exists {
					t.commands[e.Item.ID] = commandOperation{}
				} else {
					t.commands[e.Item.ID] = commandOperation{command: e.Item.Command, cwd: e.Item.CWD}
				}
			}
		} else if frame.Method == "item/completed" {
			delete(t.commands, e.Item.ID)
		}
	}
	if transient {
		if t.terminal == nil {
			return t.publishActivity(frame.Method, e)
		}
		return nil
	}
	switch frame.Method {
	case "item/completed":
		if e.Item.Type == "contextCompaction" {
			t.compacted = true
			t.window = codexContextWindow{}
		}
		if e.Item.Type == "agentMessage" && e.Item.ID != "" && e.Item.Text != "" && t.items[e.Item.ID] == "" {
			t.items[e.Item.ID] = e.Item.Text
			t.text = append(t.text, e.Item.Text)
			if t.terminal == nil {
				if err := t.activity.emit(domain.ProviderActivity{Text: e.Item.Text, ReplaceText: true, Phase: domain.LiveResponding}); err != nil {
					return err
				}
				t.agentItem = e.Item.ID
			}
		}
		if t.terminal != nil {
			return nil
		}
		if e.Item.Type == "reasoning" {
			hasDelta := t.reasoningDeltas[e.Item.ID]
			delete(t.reasoningDeltas, e.Item.ID)
			if !hasDelta && len(e.Item.Summary) > 0 {
				summary := thoughtSummary(redactDriverText(strings.Join(e.Item.Summary, "\n"), t.activity.token))
				if summary != "" {
					if err := t.activity.emit(domain.ProviderActivity{Phase: domain.LiveThinking, PhaseSummary: summary}); err != nil {
						return err
					}
				}
			}
			return t.activity.emit(domain.ProviderActivity{Phase: domain.LiveWorking})
		}
		return t.activity.codexTool(e.Item, codexCompletedToolState(e.Item))
	case "turn/completed":
		if e.Turn == nil || t.terminal != nil {
			return protocolError
		}
		t.terminal = e.Turn
		for _, item := range e.Turn.Items {
			t.commandReceipts.structured(item)
			if err := t.activity.codexTool(item, codexCompletedToolState(item)); err != nil {
				return err
			}
		}
		return t.publishMissingCommands()
	case "rawResponse/completed":
		t.meter.response(e.ResponseID, e.Usage)
	case "thread/tokenUsage/updated":
		if e.Turn == nil {
			t.window.record(e.TokenUsage)
		}
		t.meter.update(e.TokenUsage)
	case "model/rerouted":
		t.modelRerouted = true
	}
	return nil
}

func runCodex(c *codexProtocol, req domain.RunRequest, r *domain.ExecutionReceipt, event func(domain.ProviderEvent) error, compact, warm bool) error {
	if !warm {
		if err := c.initialize(); err != nil {
			return err
		}
	}
	if req.AccountID != "" && codexLoginState(c) != domain.AccountLoggedIn {
		r.Reason = "所选 Codex 账号未登录，请重新登录"
		return domain.Problem{Code: domain.PreconditionFailed, Message: r.Reason}
	}
	args := map[string]any{"cwd": req.CWD}
	if req.MCPURL != "" {
		args["config"] = map[string]any{"mcp_servers": map[string]any{
			domain.MemberMCPName: map[string]any{
				"url": req.MCPURL, "required": true,
				"http_headers":    map[string]string{"Authorization": "Bearer " + req.MCPToken},
				"omit_tools_from": []string{"deferred", "code_mode"},
			},
		}}
	}
	if req.SystemPrompt != "" {
		args["developerInstructions"] = req.SystemPrompt
	}
	if req.Model != "" {
		args["model"] = req.Model
	}
	method := "thread/start"
	if req.NativeSessionID != "" {
		method = "thread/resume"
		args["threadId"], args["excludeTurns"] = req.NativeSessionID, true
	} else {
		args["experimentalRawEvents"] = true
	}
	t := codexTurnEvents{thread: req.NativeSessionID, items: make(map[string]string)}
	if req.NativeSessionID == "" {
		t.meter.baseline = codexReading{usage: &domain.Usage{}, writes: new(int64)}
	}
	if !compact {
		t.activity = activitySink{event: event, token: req.MCPToken, cwd: req.CWD}
	}
	defer func() {
		t.meter.record(r, c.model, !compact && !t.modelRerouted)
		c.total = t.meter.latest
	}()
	if !warm {
		data, err := c.call(method, args, t.captureBaseline)
		if err != nil {
			return err
		}
		var started struct {
			Model  string
			Thread struct {
				ID, CWD, Model string
				Ephemeral      *bool
				Status         struct{ Type string }
			}
		}
		if json.Unmarshal(data, &started) != nil || !nativeID.MatchString(started.Thread.ID) ||
			started.Thread.Ephemeral == nil || *started.Thread.Ephemeral || started.Thread.Status.Type != "idle" ||
			(req.NativeSessionID != "" && started.Thread.ID != req.NativeSessionID) {
			return protocolError
		}
		c.thread = started.Thread.ID
		c.model = codexObservedModel(started.Model, started.Thread.Model)
	} else {
		t.meter.baseline = c.total
	}
	t.thread = c.thread
	r.NativeSessionID = c.thread
	if req.MCPURL != "" {
		if err := c.ready(t.captureBaseline, warm); err != nil {
			return err
		}
	}
	if cancelRequested(c.interrupt) {
		return errAdapterCancelRequested
	}
	r.State = domain.RunUnknown
	if compact {
		if _, err := c.call("thread/compact/start", map[string]any{"threadId": c.thread}, t.consume); err != nil {
			return err
		}
	} else {
		c.w.captureSession()
		params := map[string]any{"threadId": c.thread, "input": codexTextInput(req.Prompt)}
		if req.ThinkingLevel != "" && req.ThinkingLevel != "off" {
			params["effort"] = req.ThinkingLevel
		}
		var early []codexFrame
		var durableFrames, durableBytes, activityFrames, activityBytes int
		data, err := c.call("turn/start", params, func(frame codexFrame) error {
			switch frame.Method {
			case "item/completed", "turn/completed", "thread/tokenUsage/updated", "rawResponse/completed", "model/rerouted":
				durableFrames++
				durableBytes += len(frame.Params)
				if durableFrames > 256 || durableBytes > 16<<20 {
					return protocolError
				}
			default:
				if t.activity.event == nil || !(codexActivityFrame(frame.Method) || isCodexRawFunction(frame)) ||
					activityFrames >= 256 || activityBytes+len(frame.Params) > 1<<20 {
					return nil
				}
				activityFrames++
				activityBytes += len(frame.Params)
			}
			early = append(early, frame)
			return nil
		})
		var start struct{ Turn codexTurn }
		if err != nil || json.Unmarshal(data, &start) != nil || !nativeID.MatchString(start.Turn.ID) ||
			start.Turn.Status != "inProgress" || (t.turn != "" && t.turn != start.Turn.ID) {
			return protocolError
		}
		if start.Turn.ID == c.previousTurn {
			return protocolError
		}
		t.turn = start.Turn.ID
		if c.steering != nil {
			c.steering.target.Store(&domain.SteerTarget{
				NativeSessionID: t.thread, NativeTurnID: t.turn, Selection: c.steering.selection,
			})
			defer func() {
				c.steering.target.Store(nil)
				close(c.steering.stopped)
			}()
		}
		if err := acknowledge(r, event); err != nil {
			return err
		}
		for _, frame := range early {
			if err := t.consume(frame); err != nil {
				return err
			}
		}
	}
	if compact {
		req.OpenQuestion = nil
	}
	if err := c.observeTurn(&t, req.OpenQuestion); err != nil {
		return err
	}
	if t.staleApproval && t.permissionFailure == "" && (t.terminal.Status != "interrupted" || !cancelRequested(c.interrupt)) {
		t.permissionFailure = approvalBlocked
	}
	if t.permissionFailure != "" {
		r.State, r.Reason = domain.RunFailed, t.permissionFailure
		return nil
	}
	c.previousTurn = t.terminal.ID
	if t.modelRerouted {
		c.model = ""
	}
	switch t.terminal.Status {
	case "completed":
		if compact {
			if !t.compacted {
				return protocolError
			}
		} else {
			for _, item := range t.terminal.Items {
				if item.Type == "agentMessage" && item.Text != "" && t.items[item.ID] == "" {
					t.text = append(t.text, item.Text)
				}
			}
			r.Text = strings.Join(t.text, "\n")
			if r.Text == "" {
				return protocolError
			}
		}
		r.State = domain.RunSucceeded
		if !compact {
			r.Provider = modelEvidence(domain.ModelResponse)
			r.ContextWindow = t.window.observation(t.thread, req.ContextGeneration, c.model)
		}
	case "failed":
		r.State = domain.RunFailed
		r.Reason = "Codex 报告执行失败"
		if t.terminal.Error != nil {
			switch string(t.terminal.Error.CodexErrorInfo) {
			case `"modelNotFound"`, `"model_not_found"`:
				r.Reason = "当前 Codex 账户无法使用所选模型，请选择该账户支持的模型"
			}
			outcome := codexModelFailure(t.terminal.Error.CodexErrorInfo)
			if reason := modelLimitReason(outcome); reason != "" {
				r.Reason = reason
			}
			if !compact {
				r.Provider = modelEvidence(outcome)
			}
		}
	case "interrupted":
		r.State = domain.RunAborted
	default:
		return protocolError
	}
	return nil
}

func codexTextInput(text string) []map[string]any {
	return []map[string]any{{"type": "text", "text": text, "text_elements": []any{}}}
}

func (c *codexProtocol) ready(baseline func(codexFrame) error, warm bool) error {
	starting, ready := false, false
	observe := func(frame codexFrame) error {
		if frame.Method == "mcpServer/startupStatus/updated" {
			var state struct{ ThreadID, Name, Status string }
			if json.Unmarshal(frame.Params, &state) != nil {
				return protocolError
			}
			if state.ThreadID == c.thread && state.Name == domain.MemberMCPName {
				switch state.Status {
				case "starting":
					starting, ready = true, false
				case "ready":
					ready = starting
				}
			}
		}
		return baseline(frame)
	}
	if warm {
		if _, err := c.call("config/mcpServer/reload", map[string]any{}, observe); err != nil {
			return err
		}
	}
	data, err := c.call("mcpServerStatus/list", map[string]any{"threadId": c.thread, "serverName": domain.MemberMCPName}, observe)
	var result struct {
		Data []struct {
			Name, RuntimeStatus string
			Tools               map[string]json.RawMessage
		}
	}
	if err != nil || json.Unmarshal(data, &result) != nil || len(result.Data) != 1 || result.Data[0].Name != domain.MemberMCPName ||
		result.Data[0].RuntimeStatus != "connected" || result.Data[0].Tools == nil || (warm && !ready) {
		return protocolError
	}
	for name := range result.Data[0].Tools {
		if name != domain.MemberMCPReadToolGuide && !domain.ToolName(name).Valid() {
			return protocolError
		}
	}
	catalog, err := json.Marshal(result.Data[0].Tools)
	if err != nil {
		return protocolError
	}
	digest := sha256.Sum256(catalog)
	if warm && c.catalog != digest {
		return protocolError
	}
	c.catalog = digest
	return nil
}
