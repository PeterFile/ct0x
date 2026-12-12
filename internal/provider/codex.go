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

func codexHome(dir string, session domain.ID) string {
	return filepath.Join(filepath.Dir(dir), "codex-sessions", fmt.Sprintf("%x", sha256.Sum256([]byte(session))))
}

func codexConfig(dir string, req domain.RunRequest) error {
	if req.MCPURL == "" {
		return nil
	}
	tmp, err := os.CreateTemp(dir, "codex-config-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.WriteString(codexMCPConfig(req))
	closeErr := tmp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(tmp.Name(), filepath.Join(dir, "config.toml"))
}

func codexMCPConfig(req domain.RunRequest) string {
	return fmt.Sprintf(`[mcp_servers.aw_member]
url = %s
required = true
default_tools_approval_mode = "approve"
omit_tools_from = ["deferred", "code_mode"]
http_headers = { Authorization = %s }
`,
		strconv.Quote(req.MCPURL), strconv.Quote("Bearer "+req.MCPToken))
}

func codexCommand(path, dir string, req domain.RunRequest) (*exec.Cmd, error) {
	home := codexHome(dir, req.SessionID)
	if err := os.MkdirAll(home, 0700); err != nil {
		return nil, err
	}
	source := hostDir("CODEX_HOME", ".codex")
	protected := []string{source}
	var readOnly []string
	if req.CWD != "" {
		readOnly = append(readOnly, req.CWD)
	}
	auth := filepath.Join(home, "auth.json")
	if target, err := filepath.EvalSymlinks(filepath.Join(source, "auth.json")); err == nil {
		if err := os.Symlink(target, auth); err != nil && !os.IsExist(err) {
			return nil, err
		}
		link, err := os.Readlink(auth)
		if err != nil || link != target {
			return nil, protocolError
		}
		readOnly = append(readOnly, target)
		protected = append(protected, target, auth)
	}
	if err := setCodexSessionConfig(dir, home, req); err != nil {
		return nil, err
	}
	cmd := isolatedCommand(path, codexAppServerArgs(req), readOnly, []string{dir, home}, protected)
	cmd.Env = append(os.Environ(), "PATH="+proc.UserPath(), "CODEX_HOME="+home, "TMPDIR="+dir, "AW_MEMBER_MCP_TOKEN=")
	return cmd, nil
}

func allowPublicEgress(req domain.RunRequest) bool {
	return req.NetworkMode == domain.NetworkPublicEgress && req.DarwinVerification == nil &&
		!strings.HasSuffix(req.MCPURL, domain.VerifierMCPPath)
}

func codexAppServerArgs(req domain.RunRequest) []string {
	args := []string{}
	for _, feature := range strings.Fields("apps hooks shell_tool unified_exec multi_agent multi_agent_v2 code_mode code_mode_only code_mode_only_strict_3p_tools code_mode_host tool_suggest") {
		args = append(args, "-c", "features."+feature+"=false")
	}
	pluginsFlag, webSearch := "features.plugins=false", `web_search="disabled"`
	if allowPublicEgress(req) {
		pluginsFlag, webSearch = "features.plugins=true", `web_search="live"`
	}
	args = append(args,
		"-c", pluginsFlag,
		"-c", "features.view_image=true",
		"-c", "agents.enabled=false",
		"-c", webSearch,
		"-c", `cli_auth_credentials_store="file"`,
		"-c", "analytics.enabled=false",
		"-c", "notify=[]",
		"-c", "project_doc_max_bytes=0",
		"-c", `approval_policy="never"`,
		"-c", `sandbox_mode="read-only"`)
	return append(args, "app-server", "--listen", "stdio://")
}

func nativeCodexTOMLConfig(req domain.RunRequest, extraFeatures, extraSections string) string {
	webSearch, plugins := `"disabled"`, "false"
	if allowPublicEgress(req) {
		webSearch, plugins = `"live"`, "true"
	}
	return fmt.Sprintf(`approval_policy = "never"
check_for_update_on_startup = false
cli_auth_credentials_store = "file"
web_search = %s
notify = []
project_doc_max_bytes = 0
[agents]
enabled = false
[analytics]
enabled = false
[features]
plugins = %s
apps = false
hooks = false
shell_tool = true
unified_exec = true
view_image = true
multi_agent_v2 = false
code_mode = false
%srespect_system_proxy = false
system_proxy_fallback = false
%s`, webSearch, plugins, extraFeatures, extraSections)
}

func codexWorkerShellConfig(inherit string, env []string) string {
	var config strings.Builder
	fmt.Fprintf(&config, "\n[shell_environment_policy]\ninherit = %q\n[shell_environment_policy.set]\n", inherit)
	for _, pair := range env {
		key, value, _ := strings.Cut(pair, "=")
		fmt.Fprintf(&config, "%s = %q\n", key, value)
	}
	return config.String()
}

func setCodexSessionConfig(dir, home string, req domain.RunRequest) error {
	link := filepath.Join(home, "config.toml")
	if stale, err := os.Readlink(link); err == nil {
		staleDir := filepath.Dir(stale)
		if !filepath.IsAbs(stale) || filepath.Clean(stale) != stale || filepath.Base(stale) != "config.toml" ||
			filepath.Dir(staleDir) != filepath.Dir(dir) || !strings.HasPrefix(filepath.Base(staleDir), "codex-") {
			return protocolError
		}
		if info, err := os.Lstat(staleDir); err == nil {
			if !info.IsDir() {
				return protocolError
			}
			if err := os.Remove(stale); err != nil && !os.IsNotExist(err) {
				return err
			}
		} else if !os.IsNotExist(err) {
			return err
		}
		if err := os.Remove(link); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if req.MCPURL != "" {
		if err := codexConfig(dir, req); err != nil {
			return err
		}
		if err := os.Symlink(filepath.Join(dir, "config.toml"), link); err != nil {
			return err
		}
	}
	return nil
}

const codexWorkerEnvironment = "workspace-worker"

func (p *Provider) SupportsNativeVerification(id string) bool {
	return (id == "codex" || id == "pi") && (p.SupportsNativeExecution(id) || p.SupportsDarwinVerification(id))
}

type codexEnvironment struct {
	ID    string   `json:"environmentId"`
	CWD   string   `json:"cwd"`
	Roots []string `json:"runtimeWorkspaceRoots"`
}

func nativeCodexEnvironment(scope *domain.NativeExecutionScope) *codexEnvironment {
	env := &codexEnvironment{ID: codexWorkerEnvironment, CWD: scope.WorkingDir, Roots: make([]string, 0, len(scope.Roots))}
	for _, root := range scope.Roots {
		if root.Writable {
			env.Roots = append(env.Roots, root.Path)
		}
	}
	return env
}

func (env codexEnvironment) matches(want codexEnvironment) bool {
	return env.ID == want.ID && env.CWD == want.CWD && slices.Equal(env.Roots, want.Roots)
}

type codexFrame struct {
	ID                    *int
	Method                string
	Error, Result, Params json.RawMessage
}

type codexProtocol struct {
	w                    *wire
	id                   int
	thread, previousTurn string
	model                string
	total                *domain.Usage
	catalog              [32]byte
	requireWorker        func() error
	steering             *codexSteering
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
	if c.requireWorker != nil {
		if err := c.requireWorker(); err != nil {
			return codexFrame{}, err
		}
	}
	c.id++
	if err := c.w.send(map[string]any{"id": c.id, "method": method, "params": params}); err != nil {
		return codexFrame{}, err
	}
	for {
		var frame codexFrame
		if err := c.w.read(&frame); err != nil {
			return codexFrame{}, err
		}
		if frame.Method != "" {
			if frame.ID != nil {
				if err := c.w.send(map[string]any{"id": frame.ID, "error": map[string]any{"code": -32601, "message": "提供方客户端请求未获授权"}}); err != nil {
					return codexFrame{}, err
				}
			} else if consume != nil {
				if err := consume(frame); err != nil {
					return codexFrame{}, err
				}
			}
			continue
		}
		if frame.ID != nil && *frame.ID == c.id {
			return frame, nil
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
	Command, Cwd           string
	Tool, Server           string
	Success                *bool
	Error                  json.RawMessage
	CommandActions         []struct{ Type, Path string }
	Changes                []struct{ Path string }
	ExitCode               *int
}
type codexTurnEvents struct {
	thread, turn        string
	terminal            *codexTurn
	compacted           bool
	items               map[string]string
	text                []string
	first, rawFirst     *domain.Usage
	baseline, lastTotal *domain.Usage
	responses           map[string]bool
	activity            activitySink
	agentItem           string
	verifyCWD           string
	verifyEvent         func(domain.ProviderEvent) error
	verifiedCommands    map[string]bool
	window              codexContextWindow
	modelRerouted       bool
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
		if total := e.TokenUsage.Total.observation(); total != nil {
			t.baseline = total
		}
	}
	return nil
}

func (t *codexTurnEvents) consume(frame codexFrame) error {
	transient := codexActivityFrame(frame.Method)
	switch frame.Method {
	case "turn/started", "item/completed", "turn/completed", "thread/tokenUsage/updated", "rawResponse/completed", "model/rerouted":
	default:
		if !transient || t.activity.event == nil {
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
		if t.lastTotal == nil && frame.Method == "thread/tokenUsage/updated" {
			if total := e.TokenUsage.Total.observation(); total != nil {
				t.baseline = total
			}
		}
		return nil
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
		if err := t.recordVerificationCommand(e.Item); err != nil {
			return err
		}
		if e.Item.Type == "reasoning" {
			return t.activity.emit(domain.ProviderActivity{Phase: domain.LiveWorking})
		}
		return t.activity.codexTool(e.Item, codexCompletedToolState(e.Item))
	case "turn/completed":
		if e.Turn == nil || t.terminal != nil {
			return protocolError
		}
		t.terminal = e.Turn
		for _, item := range e.Turn.Items {
			if err := t.activity.codexTool(item, codexCompletedToolState(item)); err != nil {
				return err
			}
		}
	case "rawResponse/completed":
		if e.ResponseID != "" && !t.responses[e.ResponseID] {
			if len(t.responses) == 0 {
				t.rawFirst = e.Usage.observation()
			}
			t.responses[e.ResponseID] = true
		}
	case "thread/tokenUsage/updated":
		if e.Turn == nil {
			t.window.record(e.TokenUsage)
		}
		total := e.TokenUsage.Total.observation()
		if total == nil {
			return nil
		}
		if t.lastTotal == nil && e.TokenUsage.Last != nil {
			delta, last := usageDelta(total, t.baseline), e.TokenUsage.Last.codexUsage.observation()
			if delta != nil && last != nil && *delta == *last {
				t.first = last
			}
		}
		t.lastTotal = total

	case "model/rerouted":
		t.modelRerouted = true
	}
	return nil
}

func (t *codexTurnEvents) recordVerificationCommand(item codexItem) error {
	if t.verifyEvent == nil || item.Type != "commandExecution" || !nativeID.MatchString(item.ID) || item.Cwd != t.verifyCWD ||
		item.Command == "" || len(item.Command) > 64<<10 || item.ExitCode == nil ||
		(item.Status != "completed" && (item.Status != "failed" || *item.ExitCode == 0)) ||
		len(t.verifiedCommands) >= 64 || t.verifiedCommands[item.ID] {
		return nil
	}
	t.verifiedCommands[item.ID] = true
	digest := sha256.Sum256([]byte(item.Command))
	return t.verifyEvent(domain.ProviderEvent{VerificationCommand: &domain.NativeVerificationCommand{
		ItemID: item.ID, CommandSHA256: fmt.Sprintf("%x", digest), ExitCode: *item.ExitCode,
	}})
}

func runCodex(c *codexProtocol, req domain.RunRequest, r *domain.ExecutionReceipt, event func(domain.ProviderEvent) error, compact, warm bool) error {
	w := c.w
	if !warm {
		if err := c.initialize(); err != nil {
			return err
		}
	}
	args := map[string]any{"cwd": req.CWD, "sandbox": "read-only", "approvalPolicy": "never"}
	var environment *codexEnvironment
	if req.NativeScope != nil {
		environment = nativeCodexEnvironment(req.NativeScope)
		delete(args, "sandbox")
		if req.NativeSessionID == "" {
			args["environments"] = []codexEnvironment{*environment}
		} else {
			args["runtimeWorkspaceRoots"] = environment.Roots
		}
	}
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
	if req.NativeScope != nil && strings.HasSuffix(req.MCPURL, domain.VerifierMCPPath) {
		t.verifyCWD, t.verifyEvent, t.verifiedCommands = req.CWD, event, make(map[string]bool)
	}
	if req.NativeSessionID == "" {
		t.baseline = &domain.Usage{}
	}
	if !compact {
		t.activity = activitySink{event: event, token: req.MCPToken, cwd: req.CWD}
	}
	defer func() {
		r.Usage = usageDelta(t.lastTotal, t.baseline)
		if t.lastTotal != nil {
			c.total = t.lastTotal
		}
		r.FirstCallUsage = t.first
		if len(t.responses) > 0 {
			r.FirstCallUsage = t.rawFirst
		}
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
				Environments   []codexEnvironment
			}
		}
		if json.Unmarshal(data, &started) != nil || !nativeID.MatchString(started.Thread.ID) ||
			started.Thread.Ephemeral == nil || *started.Thread.Ephemeral || started.Thread.Status.Type != "idle" ||
			(req.NativeSessionID != "" && started.Thread.ID != req.NativeSessionID) {
			return protocolError
		}
		if environment != nil && (len(started.Thread.Environments) != 1 ||
			!started.Thread.Environments[0].matches(*environment)) {
			return protocolError
		}
		c.thread = started.Thread.ID
		c.model = codexObservedModel(started.Model, started.Thread.Model)
	} else {
		t.baseline = c.total
	}
	t.thread = c.thread
	r.NativeSessionID = c.thread
	if req.MCPURL != "" {
		toolCount := domain.MemberToolCount
		if strings.HasSuffix(req.MCPURL, domain.VerifierMCPPath) {
			toolCount = domain.VerifierToolCount
		}
		if err := c.ready(t.captureBaseline, warm, toolCount); err != nil {
			return err
		}
	}
	r.State = domain.RunUnknown
	if compact {
		if _, err := c.call("thread/compact/start", map[string]any{"threadId": c.thread}, t.consume); err != nil {
			return err
		}
	} else {
		params := map[string]any{"threadId": c.thread, "input": codexTextInput(req.Prompt)}
		if environment != nil {
			params["environments"] = []codexEnvironment{*environment}
			params["approvalPolicy"] = "never"
			params["sandboxPolicy"] = map[string]string{"type": "externalSandbox", "networkAccess": "restricted"}
		}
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
				if t.activity.event == nil || !codexActivityFrame(frame.Method) ||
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
	if c.steering != nil {
		if err := c.observeSteerableTurn(&t); err != nil {
			return err
		}
	} else {
		for t.terminal == nil {
			var frame codexFrame
			if err := w.read(&frame); err != nil {
				return err
			}
			if err := c.consumeTurnFrame(&t, frame); err != nil {
				return err
			}
		}
	}
	if c.requireWorker != nil {
		if err := c.requireWorker(); err != nil {
			return err
		}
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
		}
		if !compact && t.terminal.Error != nil {
			r.Provider = modelEvidence(codexModelFailure(t.terminal.Error.CodexErrorInfo))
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

func (c *codexProtocol) consumeTurnFrame(t *codexTurnEvents, frame codexFrame) error {
	if frame.ID != nil && frame.Method != "" {
		return c.w.send(map[string]any{"id": frame.ID, "error": map[string]any{"code": -32601, "message": "提供方客户端请求未获授权"}})
	}
	return t.consume(frame)
}

func (c *codexProtocol) ready(baseline func(codexFrame) error, warm bool, toolCount int) error {
	starting, ready := false, false
	observe := func(frame codexFrame) error {
		if frame.Method == "mcpServer/startupStatus/updated" {
			var state struct{ ThreadID, Name, Status string }
			if json.Unmarshal(frame.Params, &state) != nil {
				return protocolError
			}
			if state.ThreadID == c.thread && state.Name == "aw_member" {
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
	data, err := c.call("mcpServerStatus/list", map[string]any{"threadId": c.thread, "serverName": "aw_member"}, observe)
	var result struct {
		Data []struct {
			Name, RuntimeStatus string
			Tools               map[string]json.RawMessage
		}
	}
	if err != nil || json.Unmarshal(data, &result) != nil || len(result.Data) != 1 || result.Data[0].Name != "aw_member" ||
		result.Data[0].RuntimeStatus != "connected" || len(result.Data[0].Tools) != toolCount || (warm && !ready) {
		return protocolError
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
