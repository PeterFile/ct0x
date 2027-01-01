package provider

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"time"

	"agentworkspace/internal/domain"
)

type claudeInitInfo struct {
	Models      []domain.ProviderModel
	Version     string
	TokenSource string
	APIProvider string
	SessionID   string
}

type claudeConnection struct {
	w                   *wire
	cancel              <-chan struct{}
	accept              func(sessionID string) error
	accepted            bool
	warm                bool
	activity            *activitySink
	sessionID           string
	lastModel           string
	latestContextTokens *int64
	toolNames           map[string]string
	text                strings.Builder
	hasClaim            func(string) bool
}

type claudeFrame struct {
	Type    string `json:"type"`
	Request struct {
		Subtype string
		Tool    string `json:"tool_name"`
	} `json:"request"`
	Subtype      string                      `json:"subtype"`
	SessionID    string                      `json:"session_id"`
	RequestID    string                      `json:"request_id"`
	Error        json.RawMessage             `json:"error"`
	Limit        json.RawMessage             `json:"rate_limit_info"`
	IsError      bool                        `json:"is_error"`
	Result       string                      `json:"result"`
	Response     json.RawMessage             `json:"response"`
	Message      json.RawMessage             `json:"message"`
	Event        json.RawMessage             `json:"event"`
	ParentToolID string                      `json:"parent_tool_use_id"`
	TotalCostUSD json.RawMessage             `json:"total_cost_usd"`
	Usage        *claudeRawUsage             `json:"usage"`
	ModelUsage   map[string]claudeModelUsage `json:"modelUsage"`
}

type claudeRawUsage struct {
	InputTokens              *int64 `json:"input_tokens"`
	OutputTokens             *int64 `json:"output_tokens"`
	CacheReadInputTokens     *int64 `json:"cache_read_input_tokens"`
	CacheCreationInputTokens *int64 `json:"cache_creation_input_tokens"`
}

type claudeModelUsage struct {
	CostUSD                  json.RawMessage `json:"costUSD"`
	InputTokens              int64           `json:"inputTokens"`
	OutputTokens             int64           `json:"outputTokens"`
	CacheReadInputTokens     int64           `json:"cacheReadInputTokens"`
	CacheCreationInputTokens *int64          `json:"cacheCreationInputTokens"`
	ContextWindow            int64           `json:"contextWindow"`
}

type claudeLimit struct {
	Status        string
	RateLimitType string
	ErrorCode     string
	ResetsAt      int64
}

func (l claudeLimit) failure(assistantError string) *domain.ProviderRunEvidence {
	if assistantError != "" && assistantError != "rate_limit" && assistantError != "billing_error" {
		return nil
	}
	if l.Status != "rejected" && assistantError != "rate_limit" {
		return nil
	}
	outcome := domain.ModelRateLimited
	if l.Status == "rejected" {
		switch {
		case l.ErrorCode == "credits_required":
			outcome = domain.ModelCreditsExhausted
		case l.RateLimitType == "five_hour", l.RateLimitType == "seven_day", l.RateLimitType == "seven_day_opus", l.RateLimitType == "seven_day_sonnet":
			outcome = domain.ModelQuotaExhausted
		}
	}
	e := modelEvidence(outcome)
	if l.Status == "rejected" && l.ResetsAt > 0 {
		reset := time.Unix(l.ResetsAt, 0).UTC()
		if reset.Year() >= 1970 && reset.Year() <= 9999 {
			e.ResetsAt = &reset
		}
	}
	return e
}

type claudeTurnResult struct {
	failure *domain.ProviderRunEvidence
	adapterResult
	calls               []domain.UsageCall
	accounting          *domain.InferenceAccounting
	initialized         bool
	promptCacheRejected bool
	cancelledBySignal   bool
}

func (c *claudeConnection) initialize() (claudeInitInfo, error) {
	if cancelRequested(c.cancel) {
		return claudeInitInfo{}, errAdapterCancelRequested
	}
	req := map[string]any{
		"type":       "control_request",
		"request_id": "init",
		"request": map[string]any{
			"subtype":       "initialize",
			"hooks":         map[string]any{},
			"sdkMcpServers": []any{},
		},
	}
	if err := c.w.send(req); err != nil {
		return claudeInitInfo{}, err
	}
	var info claudeInitInfo
	for {
		raw, err := c.w.next(c.cancel)
		if err != nil {
			return info, err
		}
		var frame claudeFrame
		if json.Unmarshal(raw, &frame) != nil {
			return info, protocolError
		}
		if frame.Type == "system" && frame.Subtype == "init" && frame.ParentToolID == "" {
			if !c.validSessionID(frame.SessionID) || c.sessionID != "" && c.sessionID != frame.SessionID {
				return info, protocolError
			}
			info.SessionID, c.sessionID = frame.SessionID, frame.SessionID
			continue
		}
		if frame.Type != "control_response" {
			continue
		}
		var envelope struct {
			Subtype   string `json:"subtype"`
			RequestID string `json:"request_id"`
			Response  struct {
				Models  json.RawMessage `json:"models"`
				Version string          `json:"claude_code_version"`
				Account struct {
					TokenSource string `json:"tokenSource"`
					APIProvider string `json:"apiProvider"`
				} `json:"account"`
			} `json:"response"`
		}
		if json.Unmarshal(frame.Response, &envelope) != nil {
			return info, protocolError
		}
		if envelope.RequestID != "init" {
			continue
		}
		if envelope.Subtype != "success" {
			return info, protocolError
		}
		info.Models = claudeModels(envelope.Response.Models)
		info.Version = strings.TrimSpace(envelope.Response.Version)
		info.TokenSource = envelope.Response.Account.TokenSource
		info.APIProvider = envelope.Response.Account.APIProvider
		return info, nil
	}
}

func (c *claudeConnection) runTurn(req domain.RunRequest) (claudeTurnResult, error) {
	var out claudeTurnResult
	if req.NativeSessionID != "" {
		if !c.validSessionID(req.NativeSessionID) || c.sessionID != "" && req.NativeSessionID != c.sessionID {
			return out, protocolError
		}
		c.sessionID = req.NativeSessionID
	}
	var calls claudeCallStream
	var limit claudeLimit
	var assistantError string
	if cancelRequested(c.cancel) {
		out.state = domain.RunAborted
		return out, nil
	}
	c.w.captureSession()
	payload := map[string]any{
		"type":               "user",
		"session_id":         req.NativeSessionID,
		"parent_tool_use_id": nil,
		"message": map[string]any{
			"role":    "user",
			"content": req.Prompt,
		},
	}
	if err := c.w.send(payload); err != nil {
		return out, err
	}
	var questions claudeQuestions
	defer questions.close()
	cancel := c.cancel
	signalled := false
	read := func() (json.RawMessage, error) {
		raw, err := questions.next(c, cancel)
		if !errors.Is(err, errAdapterCancelRequested) {
			return raw, err
		}
		questions.close()
		cancel = nil
		signalled = true
		_ = c.w.send(map[string]any{
			"type":       "control_request",
			"request_id": "interrupt",
			"request":    map[string]any{"subtype": "interrupt"},
		})
		_ = signalIdentity(c.w.identity)
		return c.w.next(nil)
	}
	for {
		raw, err := read()
		if errors.Is(err, io.EOF) {
			if signalled {
				out.state = domain.RunAborted
				out.cancelledBySignal = true
				return out, nil
			}
			return out, io.ErrUnexpectedEOF
		}
		if err != nil {
			if signalled && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
				out.state = domain.RunAborted
				out.cancelledBySignal = true
				return out, nil
			}
			return out, err
		}
		var frame claudeFrame
		if json.Unmarshal(raw, &frame) != nil {
			return out, protocolError
		}
		if c.warm {
			if !out.initialized && (frame.Type != "system" || frame.Subtype != "init" || frame.SessionID != c.sessionID) {
				return out, protocolError
			}
			if frame.ParentToolID == "" && frame.SessionID != "" && frame.SessionID != c.sessionID {
				return out, protocolError
			}
		}
		if frame.ParentToolID == "" && c.sessionID == "" && c.validSessionID(frame.SessionID) {
			c.sessionID = frame.SessionID
		}
		rootFrame := frame.ParentToolID == "" && frame.SessionID == c.sessionID && c.sessionID != ""
		switch frame.Type {
		case "control_request", "control_cancel_request":
			if err := questions.control(c, &req, frame, raw); err != nil {
				return out, err
			}
		case "system":
			if frame.Subtype == "init" && frame.ParentToolID == "" {
				if !rootFrame {
					return out, protocolError
				}
				out.initialized = true
			}
		case "stream_event":
			if rootFrame {
				calls.observe(&frame, &req)
			}
		case "rate_limit_event":
			if rootFrame {
				var info claudeLimit
				if json.Unmarshal(frame.Limit, &info) == nil {
					limit = info
				}
			}
		case "assistant":
			if frame.SessionID != c.sessionID || c.sessionID == "" {
				continue
			}
			if rootFrame {
				assistantError = ""
				_ = json.Unmarshal(frame.Error, &assistantError)
				if assistantError == "" {
					limit = claudeLimit{}
				}
			}
			if err := c.handleAssistant(frame); err != nil {
				return out, err
			}
			if req.OpenQuestion != nil && !signalled {
				if err := questions.assistant(c, frame, raw); err != nil {
					return out, err
				}
			}
		case "user":
			if err := questions.receipt(c.w.ctx, frame, raw); err != nil {
				return out, err
			}
			if err := c.handleUserToolResults(frame); err != nil {
				return out, err
			}
		case "result":
			if !rootFrame {
				return out, protocolError
			}
			out.accepted = true
			if !c.accepted && c.accept != nil {
				if err := c.accept(c.sessionID); err != nil {
					return out, err
				}
				c.accepted = true
			}
			out.text = frame.Result
			if out.text == "" {
				out.text = c.text.String()
			}
			out.setUsage(frame, calls, req.NativeSessionID != "")
			out.contextWindow = c.buildContextWindow(req.ContextGeneration, frame.ModelUsage)
			if signalled {
				out.state = domain.RunAborted
				out.cancelledBySignal = true
				return out, nil
			}
			if questions.blocked {
				out.state, out.reason = domain.RunFailed, approvalBlocked
				return out, nil
			}
			if frame.IsError || frame.Subtype != "success" {
				out.state = domain.RunFailed
				out.exitCode = 0
				out.reason = "Claude Code 报告执行失败"
				if out.failure = limit.failure(assistantError); out.failure != nil {
					out.reason = modelLimitReason(out.failure.Outcome)
					out.text = ""
				} else if assistantError == "billing_error" {
					out.reason = "账号计费异常，请检查余额与付款设置"
					out.text = ""
				} else if len(questions.requests) == 0 && claudeCacheKeyRejection(frame.Result) {
					out.promptCacheRejected = true
				}
			} else {
				if p := questions.pending; p != nil && p.received && frame.SessionID == questions.session {
					if err := p.prompt.Record(c.w.ctx, domain.NativeResumed); err != nil {
						return out, err
					}
				}
				out.state = domain.RunSucceeded
				out.exitCode = 0
			}
			return out, nil
		}
	}
}

func claudeCacheKeyRejection(result string) bool {
	message := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(result)), "api error: ")
	return strings.HasPrefix(message, "400 ") && strings.Contains(message, "prompt_cache_key") &&
		(strings.Contains(message, "extra inputs are not permitted") || strings.Contains(message, "not supported") || strings.Contains(message, "unknown field"))
}

func (c *claudeConnection) validSessionID(id string) bool {
	if id == "" || !nativeID.MatchString(id) {
		return false
	}
	return c.hasClaim == nil || !c.hasClaim(id)
}

func (c *claudeConnection) ensureAccepted() error {
	if c.accepted || c.accept == nil {
		return nil
	}
	if err := c.accept(c.sessionID); err != nil {
		return err
	}
	c.accepted = true
	return nil
}

func (c *claudeConnection) handleAssistant(frame claudeFrame) error {
	var msg struct {
		Model   string          `json:"model"`
		Content json.RawMessage `json:"content"`
		Usage   *claudeRawUsage `json:"usage"`
	}
	if len(frame.Message) == 0 || json.Unmarshal(frame.Message, &msg) != nil {
		return nil
	}
	if msg.Model != "" && msg.Model != "<synthetic>" {
		c.lastModel = msg.Model
	}
	if msg.Usage != nil {
		counts := msg.Usage.tokens()
		total := counts.Input + counts.CacheRead + counts.CacheWrite
		if total >= 0 {
			c.latestContextTokens = &total
		}
	}
	var blocks []struct {
		Type     string          `json:"type"`
		Thinking string          `json:"thinking"`
		Text     string          `json:"text"`
		ID       string          `json:"id"`
		Name     string          `json:"name"`
		Input    json.RawMessage `json:"input"`
	}
	if json.Unmarshal(msg.Content, &blocks) != nil {
		return nil
	}
	for _, blk := range blocks {
		switch blk.Type {
		case "thinking":
			if err := c.ensureAccepted(); err != nil {
				return err
			}
			if c.activity != nil {
				summary := thoughtSummary(redactDriverText(blk.Thinking, c.activity.token))
				if err := c.activity.emit(domain.ProviderActivity{Phase: domain.LiveThinking, PhaseSummary: summary}); err != nil {
					return err
				}
			}
		case "text":
			if err := c.ensureAccepted(); err != nil {
				return err
			}
			c.text.WriteString(blk.Text)
			if c.activity != nil && blk.Text != "" {
				if err := c.activity.emit(domain.ProviderActivity{Text: blk.Text, Phase: domain.LiveResponding}); err != nil {
					return err
				}
			}
		case "tool_use":
			if err := c.ensureAccepted(); err != nil {
				return err
			}
			if c.toolNames == nil {
				c.toolNames = make(map[string]string)
			}
			if blk.ID != "" {
				c.toolNames[blk.ID] = blk.Name
			}
			if c.activity != nil && blk.ID != "" {
				if raw, ok := strings.CutPrefix(blk.Name, "mcp__"); ok {
					if server, tool, hasTool := strings.Cut(raw, "__"); hasTool {
						if err := c.activity.connectorWithMeta(blk.ID, server, tool, blk.Input, nil, domain.LiveToolRunning); err != nil {
							return err
						}
						continue
					}
				}
				kind, details := c.describeTool(blk.Name, blk.Input)
				if err := c.activity.tool(blk.ID, kind, domain.LiveToolRunning, details); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (c *claudeConnection) handleUserToolResults(frame claudeFrame) error {
	if c.activity == nil || len(frame.Message) == 0 {
		return nil
	}
	var msg struct {
		Content []struct {
			Type      string          `json:"type"`
			ToolUseID string          `json:"tool_use_id"`
			IsError   bool            `json:"is_error"`
			Content   json.RawMessage `json:"content"`
		} `json:"content"`
	}
	if json.Unmarshal(frame.Message, &msg) != nil {
		return nil
	}
	for _, blk := range msg.Content {
		if blk.Type != "tool_result" || blk.ToolUseID == "" {
			continue
		}
		name := c.toolNames[blk.ToolUseID]
		state := domain.LiveToolSucceeded
		var errRaw json.RawMessage
		if blk.IsError {
			state = domain.LiveToolFailed
			errRaw = blk.Content
		}
		if raw, ok := strings.CutPrefix(name, "mcp__"); ok {
			if server, tool, hasTool := strings.Cut(raw, "__"); hasTool {
				if err := c.activity.connectorWithMeta(blk.ToolUseID, server, tool, nil, errRaw, state); err != nil {
					return err
				}
				continue
			}
		}
		kind, _ := c.describeTool(name, nil)
		details := domain.LiveToolDetails{Name: name}
		if blk.IsError {
			details.Error = traceErrorText(blk.Content, nil)
		}
		if err := c.activity.tool(blk.ToolUseID, kind, state, details); err != nil {
			return err
		}
	}
	return nil
}

func (c *claudeConnection) describeTool(name string, rawInput json.RawMessage) (domain.LiveToolKind, domain.LiveToolDetails) {
	details := domain.LiveToolDetails{Name: name}
	switch name {
	case "Read":
		if len(rawInput) > 0 && len(rawInput) <= 64<<10 && c.activity != nil {
			var in struct {
				FilePath string `json:"file_path"`
				Path     string `json:"path"`
			}
			if json.Unmarshal(rawInput, &in) == nil {
				target := in.FilePath
				if target == "" {
					target = in.Path
				}
				details.Summary = c.activity.fileSummary(target)
				details.Detail = details.Summary
			}
		}
		return domain.LiveRead, details
	case "Glob", "Grep":
		if len(rawInput) > 0 && len(rawInput) <= 64<<10 && c.activity != nil {
			var in struct {
				FilePath string `json:"file_path"`
				Path     string `json:"path"`
				Pattern  string `json:"pattern"`
			}
			if json.Unmarshal(rawInput, &in) == nil {
				target := in.FilePath
				if target == "" {
					target = in.Path
				}
				details.Summary = c.activity.fileSummary(target)
				details.Detail = searchToolDetail(in.Pattern, details.Summary)
			}
		}
		return domain.LiveRead, details
	case "Edit", "Write", "MultiEdit", "NotebookEdit":
		if len(rawInput) > 0 && len(rawInput) <= 64<<10 && c.activity != nil {
			var in struct {
				FilePath string `json:"file_path"`
				Path     string `json:"path"`
			}
			if json.Unmarshal(rawInput, &in) == nil {
				target := in.FilePath
				if target == "" {
					target = in.Path
				}
				details.Summary = c.activity.fileSummary(target)
				details.Detail = details.Summary
			}
		}
		return domain.LiveEdit, details
	case "Bash":
		if len(rawInput) > 0 && len(rawInput) <= 64<<10 {
			var in struct {
				Command string `json:"command"`
			}
			if json.Unmarshal(rawInput, &in) == nil {
				details.Summary = commandActivitySummary(in.Command)
				details.Detail = traceCommandDetail(in.Command)
			}
		}
		return domain.LiveCommand, details
	default:
		return domain.LiveTool, details
	}
}

func (c *claudeConnection) buildContextWindow(generation string, models map[string]claudeModelUsage) *domain.ContextWindowObservation {
	if generation == "" || len(models) == 0 || c.sessionID == "" {
		return nil
	}
	selectedName := c.lastModel
	var selected claudeModelUsage
	if selectedName != "" {
		selected = models[selectedName]
	}
	if selected.ContextWindow <= 0 && len(models) == 1 {
		for name, entry := range models {
			selectedName = name
			selected = entry
		}
	}
	if selected.ContextWindow <= 0 || selectedName == "" || (c.hasClaim != nil && c.hasClaim(selectedName)) {
		return nil
	}
	var latest *int64
	if c.latestContextTokens != nil {
		v := *c.latestContextTokens
		latest = &v
	} else {
		t := selected.tokens()
		total := t.Input + t.CacheRead + t.CacheWrite
		if total > 0 {
			latest = &total
		}
	}
	return &domain.ContextWindowObservation{
		NativeSessionID: c.sessionID,
		Generation:      generation,
		Model:           selectedName,
		Basis:           domain.ContextWindowSampled,
		WindowTokens:    selected.ContextWindow,
		LatestTokens:    latest,
		ObservedAt:      time.Now().UTC(),
	}
}
