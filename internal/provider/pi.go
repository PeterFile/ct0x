package provider

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/proc"
	"agentworkspace/internal/usage"
)

//go:embed pi_thin_mcp.mjs
var piExtension []byte

var piRejected = errors.New("Pi 已拒绝执行请求")

var piAccountUnavailable = domain.Problem{Code: domain.Unavailable, Message: "所选提供方的账户尚未就绪，请重新检测"}
var piModelMismatch = domain.Problem{Code: domain.PreconditionFailed, Message: "Pi 实际使用的厂商或模型与所选模型不一致，请核对模型 ID"}

type piAccountBinding struct {
	model, defaultModel domain.PiModel
	source              string
	profile             piProfile
	api, baseURL        string
	config              executableFile
}

func (b *executableBinding) qualifiedPiModel(ref string) domain.PiModel {
	for _, candidate := range b.piModels {
		if ref == candidate.Provider+"/"+candidate.Model {
			return candidate.PiModel
		}
	}
	return domain.PiModel{}
}

func (b *executableBinding) alternateModel(ref string) domain.PiModel {
	vendor, model, qualified := strings.Cut(ref, "/")
	alternate := domain.PiModel{Provider: vendor, Model: model}
	if !qualified || !alternate.Valid() || b.piAccount.defaultModel.MatchesReference(ref, b.piModels) {
		return domain.PiModel{}
	}
	return alternate
}

func (p *Provider) AlternateModelCandidate(selection domain.ProviderSelection) func(string) bool {
	if selection.ID != "pi" || !selection.Bound() {
		return nil
	}
	binding, _ := p.observedExecutable(selection.ID)
	if binding == nil || binding.selection != selection || binding.piAccount.source == "" {
		return nil
	}
	return func(ref string) bool { return binding.alternateModel(ref).Valid() }
}

func (b *executableBinding) piAccountModel(ctx context.Context, ref string) (domain.PiModel, error) {
	account := b.piAccount
	if b.accountReady && (ref == "" || account.model.MatchesReference(ref, b.piModels)) {
		return account.model, nil
	}
	model := b.alternateModel(ref)
	if b.accountReady && !strings.Contains(ref, "/") {
		model = domain.PiModel{Provider: account.model.Provider, Model: ref}
	}
	if account.source == "" || !model.Valid() {
		return domain.PiModel{}, piAccountUnavailable
	}
	if !b.accountReady {
		return model, nil
	}
	model, err := b.resolvePiModelReference(ctx, ref)
	if err != nil {
		return domain.PiModel{}, err
	}
	if !model.Valid() || !model.MatchesReference(ref, b.piModels) {
		return domain.PiModel{}, piModelMismatch
	}
	return model, nil
}

func (p *Provider) CheckModelAccount(ctx context.Context, selection domain.ProviderSelection, ref string) error {
	if selection.ID != "pi" || !selection.Bound() {
		return domain.Unavailable
	}
	binding, _ := p.observedExecutable(selection.ID)
	if binding == nil || binding.selection != selection {
		return domain.Unavailable
	}
	model, err := binding.piAccountModel(ctx, ref)
	if err != nil {
		return err
	}
	err = binding.checkPiModelAccount(ctx, model)
	if current, _ := p.observedExecutable(selection.ID); current != binding {
		return domain.Unavailable
	}
	return err
}

func (p *Provider) UsePiModel(model domain.PiModel) {
	p.bindingMu.Lock()
	defer p.bindingMu.Unlock()
	if p.piModel == model {
		return
	}
	p.piModel = model
	if p.observed == nil {
		p.observed = make(map[string]*executableBinding)
	}
	p.observed["pi"] = nil
}

func (p *Provider) piModelChoice() domain.PiModel {
	p.bindingMu.Lock()
	defer p.bindingMu.Unlock()
	return p.piModel
}

func hostDir(env string, parts ...string) string {
	if dir := os.Getenv(env); dir != "" {
		if abs, err := filepath.Abs(dir); err == nil {
			return abs
		}
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(append([]string{home}, parts...)...)
}

func readOnlyLinks(source, dir string, names ...string) ([]string, error) {
	protected := []string{source}
	for _, name := range names {
		target := filepath.Join(source, name)
		resolved, err := filepath.EvalSymlinks(target)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if err := os.Symlink(resolved, filepath.Join(dir, name)); err != nil {
			return nil, err
		}
		protected = append(protected, resolved)
	}
	return protected, nil
}

func snapshotProfile(source, dir, settings string, names ...string) error {
	if source == "" {
		return nil
	}
	if _, err := readOnlyLinks(source, dir, names...); err != nil {
		return err
	}
	data, err := os.ReadFile(filepath.Join(source, settings))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, settings), data, 0600)
}

type ordinaryPiControl struct {
	command *exec.Cmd
	target  func(string)
	egress  *nativeModelEgress
	close   func()
}

type ordinaryPiSpec struct {
	dir, home, auth, sessionDir, bindingFile, extension, prompt string
	readOnly, protected                                         []string
	model                                                       domain.PiModel
}

func (p *Provider) piCommand(ctx context.Context, run *piRun, req domain.RunRequest, account piAccountBinding, binding string,
	options nativePiOptions) (*exec.Cmd, func(), error) {
	path, dir := run.scope.binary.Path, run.dir
	source := account.source
	home, authTarget, cleanup, err := preparePiHome(dir, source)
	if err != nil {
		return nil, nil, err
	}
	success := false
	defer func() {
		if !success {
			cleanup()
		}
	}()
	protected, err := readOnlyLinks(source, home, "models.json", "settings.json")
	if err != nil {
		return nil, nil, err
	}
	readOnly := append([]string(nil), protected[1:]...)
	if req.CWD != "" {
		readOnly = append(readOnly, req.CWD)
	}
	if authTarget != "" {
		readOnly = append(readOnly, authTarget)
		protected = append(protected, authTarget, filepath.Join(home, "auth.json"))
	}
	extension := filepath.Join(dir, "pi_thin_mcp.mjs")
	if binding != "" {
		readOnly = append(readOnly, filepath.Dir(binding))
		protected = append(protected, filepath.Dir(binding), extension)
	}
	if err := os.WriteFile(extension, piExtension, 0400); err != nil {
		return nil, nil, err
	}
	data, err := os.ReadFile(extension)
	if err != nil || sha256.Sum256(data) != sha256.Sum256(piExtension) {
		return nil, nil, protocolError
	}
	if err := os.WriteFile(filepath.Join(home, "mcp.json"), []byte(`{"mcpServers":{},"autoEnableCodemode":false}`), 0400); err != nil {
		return nil, nil, err
	}
	sessionDir, err := preparePiSessionDir(p.runtimeDir, req.SessionID)
	if err != nil {
		return nil, nil, err
	}
	args, err := appendPiSessionArgs(piRPCArgs(sessionDir, extension, run.questions), sessionDir, req.NativeSessionID)
	if err != nil {
		return nil, nil, err
	}
	var system string
	if req.SystemPrompt != "" {
		system = filepath.Join(dir, "instructions.md")
		if err := os.WriteFile(system, []byte(req.SystemPrompt), 0400); err != nil {
			return nil, nil, err
		}
		args = append(args, "--system-prompt", system)
	}
	if req.Model != "" && !account.model.MatchesReference(req.Model, run.scope.binding.piModels) {
		args = append(args, "--model", req.Model)
	} else {
		args = append(args, "--provider", account.model.Provider, "--model", account.model.Model)
	}
	if req.ThinkingLevel != "" {
		args = append(args, "--thinking", req.ThinkingLevel)
	}
	if req.OrdinaryKernel {
		launch, err := prepareOrdinaryPi(ctx, run.scope.binding, req, args, ordinaryPiSpec{
			dir: dir, home: home, auth: authTarget, sessionDir: sessionDir, bindingFile: binding,
			extension: extension, prompt: system, readOnly: readOnly, protected: protected, model: account.model,
		}, options)
		if err != nil {
			return nil, nil, err
		}
		run.ordinary = launch
		run.egress = launch.egress
		success = true
		return launch.command, cleanup, nil
	}
	cmd := piIsolatedCommand(path, args, readOnly, []string{dir, home, sessionDir}, protected, home, authTarget)
	if cmd.Env == nil {
		cmd.Env = os.Environ()
	}
	cmd.Env = append(cmd.Env, "PATH="+proc.UserPath(), "PI_CODING_AGENT_DIR="+home, "PI_OFFLINE=1", "TMPDIR="+dir,
		"AW_PI_NATIVE_URL=", "AW_MEMBER_MCP_URL="+req.MCPURL, "AW_MEMBER_MCP_TOKEN=", "AW_MEMBER_MCP_BINDING_FILE="+binding)
	if strings.HasPrefix(account.baseURL, "http://") {
		cmd.Env, err = run.warmGateway(cmd.Env, req.MCPURL)
		if err != nil {
			return nil, nil, err
		}
	}
	success = true
	return cmd, cleanup, nil
}

func preparePiSessionDir(runtimeDir string, id domain.ID) (string, error) {
	dir := filepath.Join(runtimeDir, "pi-sessions", fmt.Sprintf("%x", sha256.Sum256([]byte(id))))
	return dir, os.MkdirAll(dir, 0700)
}

func piRPCArgs(sessionDir, extension string, questions bool) []string {
	args := []string{"--mode", "rpc", "--offline", "--no-approve", "--no-context-files",
		"--no-skills", "--no-prompt-templates", "--no-themes", "--no-extensions",
		"--session-dir", sessionDir, "-e", "builtin:mcp", "-e", extension}
	if questions {
		args = append(args, "--aw-questions")
	}
	return args
}

func appendPiSessionArgs(args []string, directory, nativeID string) ([]string, error) {
	if nativeID == "" {
		return args, nil
	}
	files, err := filepath.Glob(filepath.Join(directory, "*.jsonl"))
	if err != nil {
		return nil, err
	}
	var match string
	for _, file := range files {
		if piSessionFile(file, nativeID) {
			if match != "" {
				return nil, protocolError
			}
			match = file
		}
	}
	if match == "" {
		return nil, domain.Problem{Code: domain.PreconditionFailed, Message: "找不到待续接的 Pi 原生会话"}
	}
	return append(args, "--session", match), nil
}

func piSessionFile(path, id string) bool {
	stat, err := os.Lstat(path)
	if err != nil || !stat.Mode().IsRegular() {
		return false
	}
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	defer file.Close()
	var header struct{ Type, ID string }
	scan := bufio.NewScanner(file)
	return scan.Scan() && json.Unmarshal(scan.Bytes(), &header) == nil && header.Type == "session" && header.ID == id
}

type piFrame struct {
	ID, Type, Command     string
	Success, Aborted      *bool
	Data                  json.RawMessage
	Message               json.RawMessage
	AssistantMessageEvent struct{ Type, Delta string }
	ToolCallID, ToolName  string
	Args, Result          json.RawMessage
	IsError               *bool
}

func piResponse(w *wire, command string, params map[string]any) (json.RawMessage, error) {
	return piResponseWithID(w, command, command, params)
}

func piResponseWithID(w *wire, command, id string, params map[string]any) (json.RawMessage, error) {
	params["id"], params["type"] = id, command
	if err := w.send(params); err != nil {
		return nil, err
	}
	for {
		var frame piFrame
		if err := w.read(&frame); err != nil {
			return nil, err
		}
		if frame.Type == "response" && frame.ID == id && frame.Command == command {
			if frame.Success == nil {
				return nil, protocolError
			}
			if !*frame.Success {
				return nil, piRejected
			}
			return frame.Data, nil
		}
	}
}

type piState struct {
	SessionID, SessionFile    string
	IsStreaming, IsCompacting bool
	Model                     struct {
		Provider, ID, API, BaseURL string
		Cost                       usage.Price
	}
}

func (s piState) model() domain.PiModel {
	model := domain.PiModel{Provider: s.Model.Provider, Model: s.Model.ID}
	if s.Model.API == "pi-virtual" || !model.Valid() {
		return domain.PiModel{}
	}
	return model
}

func readPiState(w *wire) (piState, error) {
	return readPiStateWithID(w, "get_state")
}

func readPiStateWithID(w *wire, id string) (state piState, err error) {
	data, err := piResponseWithID(w, "get_state", id, map[string]any{})
	if err != nil {
		return state, err
	}
	if json.Unmarshal(data, &state) != nil || !nativeID.MatchString(state.SessionID) {
		return state, protocolError
	}
	return state, nil
}

func samplePiContextWindow(w *wire, state piState, generation string) (*domain.ContextWindowObservation, error) {
	model := state.model()
	if generation == "" || !model.Valid() {
		return nil, nil
	}
	parent := w.ctx
	ctx, cancel := context.WithTimeout(parent, 500*time.Millisecond)
	defer cancel()
	w.ctx = ctx
	defer func() { w.ctx = parent }()

	id := "context-" + rand.Text()
	data, err := piResponseWithID(w, "get_session_stats", id, map[string]any{})
	if err != nil {
		return nil, err
	}
	var stats struct {
		SessionID    string
		ContextUsage *struct {
			Tokens, ContextWindow *int64
		}
	}
	if json.Unmarshal(data, &stats) != nil || stats.SessionID != state.SessionID {
		return nil, nil
	}
	usage := stats.ContextUsage
	if usage == nil || usage.Tokens == nil || *usage.Tokens < 0 || usage.ContextWindow == nil || *usage.ContextWindow <= 0 {
		return nil, nil
	}
	current, err := readPiStateWithID(w, id+"-state")
	if err != nil {
		return nil, err
	}
	if current.IsStreaming || current.IsCompacting || current.SessionID != state.SessionID ||
		current.SessionFile != state.SessionFile || current.model() != model {
		return nil, protocolError
	}
	return &domain.ContextWindowObservation{
		NativeSessionID: state.SessionID, Generation: generation, Model: model.Provider + "/" + model.Model,
		Basis: domain.ContextWindowEstimated, WindowTokens: *usage.ContextWindow, LatestTokens: usage.Tokens, ObservedAt: time.Now().UTC(),
	}, nil
}

func runPi(w *wire, req domain.RunRequest, state piState, r *domain.ExecutionReceipt, event func(domain.ProviderEvent) error, compact bool, kernel nativePiRun) error {
	model := state.model()
	r.NativeSessionID = state.SessionID
	r.Provider = &domain.ProviderRunEvidence{PiModel: model, PiAccountProvider: model.Provider, ObservedAt: time.Now().UTC()}
	r.State = domain.RunUnknown
	if compact {
		data, err := piResponse(w, "compact", map[string]any{})
		if errors.Is(err, piRejected) {
			r.State = domain.RunFailed
			r.Reason = "Pi 已拒绝本次会话压缩"
			return err
		}
		var result struct{ FirstKeptEntryID string }
		if err != nil || json.Unmarshal(data, &result) != nil || result.FirstKeptEntryID == "" ||
			!piSessionFile(state.SessionFile, state.SessionID) {
			return protocolError
		}
		r.State = domain.RunSucceeded
		return nil
	}
	if err := w.send(map[string]any{"type": "prompt", "id": "prompt", "message": req.Prompt}); err != nil {
		return err
	}
	var lastStop string
	var settled *bool
	accepted, sawAssistant := false, false
	seen := make(map[piCallKey]bool)
	activity := activitySink{event: event, token: req.MCPToken, cwd: req.CWD}
	questions := piQuestions{session: state.SessionID, open: req.OpenQuestion, kernel: kernel}
	defer questions.close()
	var liveStarted, liveAssistant, newText bool
	for !accepted || settled == nil {
		var frame piFrame
		if err := questions.read(w, &frame); err != nil {
			return err
		}
		switch frame.Type {
		case "response":
			if frame.ID != "prompt" || frame.Command != "prompt" {
				continue
			}
			var data struct{ Disposition string }
			if frame.Success == nil || !*frame.Success || json.Unmarshal(frame.Data, &data) != nil || data.Disposition != "started" {
				return protocolError
			}
			accepted = true
			if err := acknowledge(r, event); err != nil {
				return err
			}
		case "agent_start":
			liveStarted = accepted
		case "message_start":
			if !liveStarted {
				continue
			}
			var msg struct{ Role, Provider, Model string }
			liveAssistant = json.Unmarshal(frame.Message, &msg) == nil && msg.Role == "assistant" &&
				msg.Provider == model.Provider && msg.Model == model.Model
			newText = liveAssistant
			if liveAssistant {
				if err := questions.resumed(w.ctx); err != nil {
					return err
				}
			}
		case "message_update":
			if !liveAssistant {
				continue
			}
			update := frame.AssistantMessageEvent
			switch update.Type {
			case "text_delta":
				if update.Delta == "" {
					continue
				}
				if err := activity.emit(domain.ProviderActivity{Text: update.Delta, ReplaceText: newText, Phase: domain.LiveResponding}); err != nil {
					return err
				}
				newText = false
			case "thinking_start", "thinking_delta", "thinking_end":
				phase := domain.LiveThinking
				if update.Type == "thinking_end" {
					phase = domain.LiveWorking
				}
				if err := activity.emit(domain.ProviderActivity{Phase: phase}); err != nil {
					return err
				}
			}
		case "tool_execution_start", "tool_execution_update", "tool_execution_end":
			if liveStarted {
				if frame.ToolName == piQuestionTool {
					if err := questions.tool(w.ctx, frame); err != nil {
						return err
					}
				}
				if err := publishPiTool(&activity, frame); err != nil {
					return err
				}
			}
		case "message_end":
			liveAssistant = false
			var msg struct {
				Role, StopReason, Provider, Model, ResponseID string
				Timestamp                                     json.RawMessage
				Content                                       json.RawMessage
				Usage                                         *piCallUsage
			}
			if json.Unmarshal(frame.Message, &msg) != nil {
				return protocolError
			}
			if msg.Role != "assistant" {
				continue
			}
			if msg.Provider != model.Provider || msg.Model != model.Model {
				r.Provider = nil
				r.Reason = "Pi 的模型回执与本轮核验不一致，需对账"
				return protocolError
			}
			var content []struct{ Type, Text, ID, Name string }
			if json.Unmarshal(msg.Content, &content) != nil {
				return protocolError
			}
			first := !sawAssistant
			sawAssistant = true
			lastStop = msg.StopReason
			var text strings.Builder
			for _, block := range content {
				if liveStarted && msg.StopReason == "toolUse" && block.Type == "toolCall" && block.Name == piQuestionTool {
					questions.offer(block.ID)
				}
				if block.Type == "text" {
					text.WriteString(block.Text)
				}
			}
			r.Text = text.String()
			if liveStarted && r.Text != "" {
				if err := activity.emit(domain.ProviderActivity{Text: r.Text, ReplaceText: true, Phase: domain.LiveResponding}); err != nil {
					return err
				}
			}
			if call, ok := msg.Usage.call(model.Model, state.Model.Cost); ok {
				key := piCallKey{msg.ResponseID, string(msg.Timestamp), call.UsageTokens}
				if key.responseID != "" {
					if seen[key] {
						continue
					}
					seen[key] = true
				}
				r.UsageCalls = append(r.UsageCalls, call)
				count := domain.Usage{InputTokens: call.Input + call.CacheRead + call.CacheWrite, CacheReadTokens: call.CacheRead, OutputTokens: call.Output}
				if r.Usage == nil {
					r.Usage = &domain.Usage{}
				}
				r.Usage.InputTokens += count.InputTokens
				r.Usage.CacheReadTokens += count.CacheReadTokens
				r.Usage.OutputTokens += count.OutputTokens
				if first && lastStop != "error" && lastStop != "aborted" {
					r.FirstCallUsage = &count
				}
			}
		case "agent_settled":
			settled = frame.Aborted
		}
	}
	if !piSessionFile(state.SessionFile, state.SessionID) {
		return protocolError
	}
	switch {
	case *settled || lastStop == "aborted":
		r.State = domain.RunAborted
	case lastStop == "error":
		r.State = domain.RunFailed
		r.Reason = "Pi 报告模型执行失败"
	case lastStop == "stop" && r.Text != "":
		r.State = domain.RunSucceeded
	case lastStop == "length":
		r.State = domain.RunTruncated
	default:
		return protocolError
	}
	if r.State == domain.RunSucceeded || r.State == domain.RunTruncated {
		r.Provider.Outcome, r.Provider.ObservedAt = domain.ModelResponse, time.Now().UTC()
	}
	return nil
}

func publishPiTool(activity *activitySink, frame piFrame) error {
	var kind domain.LiveToolKind
	switch frame.ToolName {
	case "read", "grep", "find", "ls":
		kind = domain.LiveRead
	case "write":
		kind = domain.LiveWrite
	case "edit":
		kind = domain.LiveEdit
	case "bash":
		kind = domain.LiveCommand
	default:
		kind = domain.LiveTool
	}
	state := domain.LiveToolRunning
	if frame.Type == "tool_execution_end" {
		if frame.IsError == nil {
			return nil
		}
		state = domain.LiveToolSucceeded
		if *frame.IsError {
			state = domain.LiveToolFailed
		}
	}
	if name, ok := strings.CutPrefix(frame.ToolName, "mcp__"); ok {
		server, tool, _ := strings.Cut(name, "__")
		return activity.connector(frame.ToolCallID, server, tool, state)
	}
	var details domain.LiveToolDetails
	if kind != domain.LiveTool {
		details.Name = frame.ToolName
	}
	var args struct{ Path, Command string }
	if len(frame.Args) <= 4096 && json.Unmarshal(frame.Args, &args) == nil {
		switch kind {
		case domain.LiveCommand:
			details.Summary = commandActivitySummary(args.Command)
		case domain.LiveRead, domain.LiveWrite, domain.LiveEdit:
			details.Summary = activity.fileSummary(args.Path)
		}
	}
	return activity.tool(frame.ToolCallID, kind, state, details)
}
