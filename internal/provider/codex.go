package provider

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"agentworkspace/internal/domain"
)

func codexCommand(path, dir string, req domain.RunRequest) (*exec.Cmd, error) {
	home := filepath.Join(filepath.Dir(dir), "codex-sessions", fmt.Sprintf("%x", sha256.Sum256([]byte(req.SessionID))))
	if err := os.MkdirAll(home, 0700); err != nil {
		return nil, err
	}
	source := hostDir("CODEX_HOME", ".codex")
	protected := []string{source}
	auth := filepath.Join(home, "auth.json")
	if target, err := filepath.EvalSymlinks(filepath.Join(source, "auth.json")); err == nil {
		if err := os.Symlink(target, auth); err != nil && !os.IsExist(err) {
			return nil, err
		}
		link, err := os.Readlink(auth)
		if err != nil || link != target {
			return nil, protocolError
		}
		protected = append(protected, target, auth)
	}
	args := []string{}
	for _, feature := range strings.Fields("plugins apps hooks shell_tool view_image unified_exec multi_agent multi_agent_v2 code_mode code_mode_only code_mode_host tool_suggest") {
		args = append(args, "-c", "features."+feature+"=false")
	}
	args = append(args,
		"-c", "agents.enabled=false",
		"-c", `web_search="disabled"`,
		"-c", `cli_auth_credentials_store="file"`,
		"-c", "analytics.enabled=false",
		"-c", "notify=[]",
		"-c", "project_doc_max_bytes=0",
		"-c", `approval_policy="never"`,
		"-c", `sandbox_mode="read-only"`)
	if req.MCPURL != "" {
		args = append(args,
			"-c", "mcp_servers.aw_member.url="+strconv.Quote(req.MCPURL),
			"-c", `mcp_servers.aw_member.bearer_token_env_var="AW_MEMBER_MCP_TOKEN"`,
			"-c", "mcp_servers.aw_member.required=true")
	}
	args = append(args, "app-server", "--listen", "stdio://")
	cmd := isolatedCommand(path, args, []string{dir, home}, protected)
	cmd.Env = append(os.Environ(), "CODEX_HOME="+home, "TMPDIR="+dir, "AW_MEMBER_MCP_TOKEN="+req.MCPToken)
	return cmd, nil
}

type codexFrame struct {
	ID                    *int
	Method                string
	Error, Result, Params json.RawMessage
}

type codexProtocol struct {
	w      *wire
	id     int
	thread string
}

func (c *codexProtocol) call(method string, params any, consume func(codexFrame) error) (json.RawMessage, error) {
	c.id++
	if err := c.w.send(map[string]any{"id": c.id, "method": method, "params": params}); err != nil {
		return nil, err
	}
	for {
		var frame codexFrame
		if err := c.w.read(&frame); err != nil {
			return nil, err
		}
		if frame.Method != "" {
			if frame.ID != nil {
				if err := c.w.send(map[string]any{"id": frame.ID, "error": map[string]any{"code": -32601, "message": "提供方客户端请求未获授权"}}); err != nil {
					return nil, err
				}
			} else if consume != nil {
				if err := consume(frame); err != nil {
					return nil, err
				}
			}
			continue
		}
		if frame.ID != nil && *frame.ID == c.id {
			if len(frame.Error) != 0 || len(frame.Result) == 0 {
				return nil, protocolError
			}
			return frame.Result, nil
		}
	}
}

func (c *codexProtocol) initialize() error {
	data, err := c.call("initialize", map[string]any{
		"clientInfo":   map[string]any{"name": "agent_workspace", "version": "1"},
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
}
type codexItem struct{ ID, Type, Text string }
type codexTurnEvents struct {
	thread, turn        string
	terminal            *codexTurn
	compacted           bool
	items               map[string]string
	text                []string
	first, rawFirst     *domain.Usage
	baseline, lastTotal *domain.Usage
	responses           map[string]bool
}

type codexEvent struct {
	ThreadID, TurnID, ResponseID string
	Turn                         *codexTurn
	Item                         codexItem
	TokenUsage                   struct{ Total, Last *codexUsage }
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
		if total := e.TokenUsage.Total.observation(); total != nil {
			t.baseline = total
		}
	}
	return nil
}

func (t *codexTurnEvents) consume(frame codexFrame) error {
	switch frame.Method {
	case "item/completed", "turn/completed", "thread/tokenUsage/updated", "rawResponse/completed", "thread/compacted":
	default:
		return nil
	}
	var e codexEvent
	if json.Unmarshal(frame.Params, &e) != nil {
		return protocolError
	}
	if e.ThreadID != t.thread {
		return nil
	}
	if e.Turn != nil {
		e.TurnID = e.Turn.ID
	}
	if !nativeID.MatchString(e.TurnID) {
		return protocolError
	}
	if t.turn == "" {
		t.turn = e.TurnID
	}
	if e.TurnID != t.turn {
		if t.lastTotal == nil {
			return t.captureBaseline(frame)
		}
		return nil
	}
	switch frame.Method {
	case "item/completed":
		if e.Item.Type == "contextCompaction" {
			t.compacted = true
		}
		if e.Item.Type == "agentMessage" && e.Item.ID != "" && e.Item.Text != "" && t.items[e.Item.ID] == "" {
			t.items[e.Item.ID] = e.Item.Text
			t.text = append(t.text, e.Item.Text)
		}
	case "thread/compacted":
		t.compacted = true
	case "turn/completed":
		if e.Turn == nil || t.terminal != nil {
			return protocolError
		}
		t.terminal = e.Turn
	case "rawResponse/completed":
		if e.ResponseID != "" && !t.responses[e.ResponseID] {
			if len(t.responses) == 0 {
				t.rawFirst = e.Usage.observation()
			}
			t.responses[e.ResponseID] = true
		}
	case "thread/tokenUsage/updated":
		total := e.TokenUsage.Total.observation()
		if total == nil {
			return nil
		}
		if t.lastTotal == nil {
			delta, last := usageDelta(total, t.baseline), e.TokenUsage.Last.observation()
			if delta != nil && last != nil && *delta == *last {
				t.first = last
			}
		}
		t.lastTotal = total

	}
	return nil
}

func runCodex(w *wire, req domain.RunRequest, r *domain.ExecutionReceipt, event func(domain.ProviderEvent) error, compact bool) error {
	c := codexProtocol{w: w}
	if err := c.initialize(); err != nil {
		return err
	}
	args := map[string]any{"cwd": req.CWD, "sandbox": "read-only", "approvalPolicy": "never"}
	if req.SystemPrompt != "" {
		args["baseInstructions"] = req.SystemPrompt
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
	t := codexTurnEvents{thread: req.NativeSessionID, items: make(map[string]string), responses: make(map[string]bool)}
	if req.NativeSessionID == "" {
		t.baseline = &domain.Usage{}
	}
	defer func() {
		r.Usage = usageDelta(t.lastTotal, t.baseline)
		r.FirstCallUsage = t.first
		if len(t.responses) > 0 {
			r.FirstCallUsage = t.rawFirst
		}
	}()
	data, err := c.call(method, args, t.captureBaseline)
	if err != nil {
		return err
	}
	var started struct {
		Thread struct {
			ID, CWD   string
			Ephemeral *bool
			Status    struct{ Type string }
		}
	}
	if json.Unmarshal(data, &started) != nil || !nativeID.MatchString(started.Thread.ID) ||
		started.Thread.Ephemeral == nil || *started.Thread.Ephemeral || started.Thread.Status.Type != "idle" ||
		(req.NativeSessionID != "" && started.Thread.ID != req.NativeSessionID) {
		return protocolError
	}
	c.thread = started.Thread.ID
	t.thread = c.thread
	r.NativeSessionID = c.thread
	if req.MCPURL != "" {
		data, err := c.call("mcpServerStatus/list", map[string]any{"threadId": c.thread, "serverName": "aw_member"}, t.captureBaseline)
		var result struct {
			Data []struct {
				Name, RuntimeStatus string
				Tools               map[string]json.RawMessage
			}
		}
		if err != nil || json.Unmarshal(data, &result) != nil || len(result.Data) != 1 ||
			result.Data[0].Name != "aw_member" || result.Data[0].RuntimeStatus != "connected" || len(result.Data[0].Tools) != 16 {
			return protocolError
		}
	}
	r.State = domain.RunUnknown
	if compact {
		if _, err := c.call("thread/compact/start", map[string]any{"threadId": c.thread}, t.consume); err != nil {
			return err
		}
	} else {
		params := map[string]any{"threadId": c.thread, "input": []any{map[string]any{"type": "text", "text": req.Prompt, "text_elements": []any{}}}}
		if req.ThinkingLevel != "" && req.ThinkingLevel != "off" {
			params["effort"] = req.ThinkingLevel
		}
		var early []codexFrame
		var earlyBytes int
		data, err := c.call("turn/start", params, func(frame codexFrame) error {
			switch frame.Method {
			case "item/completed", "turn/completed", "thread/tokenUsage/updated", "rawResponse/completed", "thread/compacted":
				earlyBytes += len(frame.Params)
				if len(early) >= 256 || earlyBytes > 16<<20 {
					return protocolError
				}
				early = append(early, frame)
			}
			return nil
		})
		var start struct{ Turn codexTurn }
		if err != nil || json.Unmarshal(data, &start) != nil || !nativeID.MatchString(start.Turn.ID) ||
			start.Turn.Status != "inProgress" || (t.turn != "" && t.turn != start.Turn.ID) {
			return protocolError
		}
		t.turn = start.Turn.ID
		for _, frame := range early {
			if err := t.consume(frame); err != nil {
				return err
			}
		}
		if err := acknowledge(r, event); err != nil {
			return err
		}
	}
	for t.terminal == nil {
		var frame codexFrame
		if err := w.read(&frame); err != nil {
			return err
		}
		if frame.ID != nil && frame.Method != "" {
			if err := w.send(map[string]any{"id": frame.ID, "error": map[string]any{"code": -32601, "message": "提供方客户端请求未获授权"}}); err != nil {
				return err
			}
			continue
		}
		if err := t.consume(frame); err != nil {
			return err
		}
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
	case "failed":
		r.State = domain.RunFailed
		r.Reason = "Codex 报告执行失败"
	case "interrupted":
		r.State = domain.RunAborted
	default:
		return protocolError
	}
	return nil
}
