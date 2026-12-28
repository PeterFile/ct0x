//go:build darwin || linux

package provider

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
	"golang.org/x/sys/unix"
)

const piMachineAPI = "openai-completions"

type piMachineSettings struct {
	APIKey  string           `json:"apiKey,omitempty"`
	BaseURL string           `json:"baseUrl"`
	API     string           `json:"api"`
	Models  []piMachineEntry `json:"models"`
}

type piMachineEntry struct {
	piModelInfo
	ID             string         `json:"id"`
	BaseURL        string         `json:"baseUrl,omitempty"`
	API            string         `json:"api,omitempty"`
	ContextWindow  int            `json:"contextWindow,omitempty"`
	MaxTokens      int            `json:"maxTokens,omitempty"`
	SamplingParams map[string]any `json:"samplingParams,omitempty"`
}

type piMachinePlan struct {
	binding        *executableBinding
	model          domain.ConnectionModel
	settings       piMachineSettings
	destination    string
	config         executableFile
	auth           piMachineCredential
	builtinCatalog bool
	local          *piLocalGateway
}

type piMachineCredential struct {
	file   executableFile
	digest [sha256.Size]byte
}

func pinPiMachineCredential(path string) (piMachineCredential, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return piMachineCredential{}, domain.Unavailable
	}
	auth := os.NewFile(uintptr(fd), path)
	defer auth.Close()
	info, err := auth.Stat()
	const maxAuthBytes = 4 << 20
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() < 1 || info.Size() > maxAuthBytes {
		return piMachineCredential{}, domain.Unavailable
	}
	var before, after unix.Stat_t
	if unix.Fstat(fd, &before) != nil || before.Size != info.Size() || before.Uid != uint32(os.Geteuid()) {
		return piMachineCredential{}, domain.Unavailable
	}
	hash := sha256.New()
	count, err := io.Copy(hash, io.LimitReader(auth, maxAuthBytes+1))
	if err != nil || unix.Fstat(fd, &after) != nil || count != before.Size || after.Size != before.Size ||
		after.Mtim != before.Mtim || after.Mode != before.Mode || after.Uid != before.Uid {
		return piMachineCredential{}, domain.Unavailable
	}
	file := executableFileFromStat(path, after)
	file.changed = unix.Timespec{}
	return piMachineCredential{file: file, digest: [sha256.Size]byte(hash.Sum(nil))}, nil
}

type piMachineOptions struct {
	dial    nativeModelDial
	modelCA []byte
}

func (p *piDriver) MachineModelPriority() int {
	if p.machinePiChoice().Valid() {
		return 2
	}
	return 0
}

func (p *piDriver) RunMachineModel(ctx context.Context, req MachineModelRequest) (MachineModelReply, error) {
	reply := MachineModelReply{State: domain.CompactionFailed}
	choice := p.machinePiChoice()
	if req.requiresBinding() {
		choice = p.piModelChoice()
		if req.Purpose == MachineModelNaming && req.Model == "" {
			req.Model = choice.Provider + "/" + choice.Model
		}
		if !choice.Valid() || req.Model != choice.Provider+"/"+choice.Model || req.Bind == nil {
			return reply, piModelMismatch
		}
	}
	plan, current, err := p.selectPiMachinePlan(choice)
	switch req.Purpose {
	case MachineModelRoute:
		if err == nil {
			reply, err = p.routes.run(ctx, req, piProtectedRoute(plan, current, req, p.machineOptions))
		}
		reply.ObserveRoute = func(outcome error) { p.recordPiRoute(plan.binding, outcome) }
		if errors.Is(err, piStructuredUnavailable) {
			err = errors.Join(err, routeproposal.ErrUnsupported)
		}
		return reply, err
	case MachineModelSummary, MachineModelInspection, MachineModelNaming:
		if err != nil {
			return reply, err
		}
		return runPiMachineModel(ctx, plan, current, req, p.machineOptions)
	default:
		return reply, domain.Invalid
	}
}

func (p *piDriver) ConnectionObservation(status domain.ProviderStatus) *domain.RouteObservation {
	p.bindingMu.Lock()
	defer p.bindingMu.Unlock()
	b := p.observed
	if b == nil || p.piRouteBinding != b || b.selection != status.Selection() ||
		b.pi().account.model != status.Connection.ResolvedModel || b.pi().account.revision() != status.Connection.ConfigRevision {
		return nil
	}
	return p.piRoute
}

func (p *piDriver) recordPiRoute(b *executableBinding, err error) {
	if b == nil || errors.Is(err, context.Canceled) {
		return
	}
	result := &domain.RouteObservation{ObservedAt: time.Now().UTC()}
	if err != nil {
		result.Reason = "Pi 后台选人未通过核验，仍可由默认或指定成员接话"
		var problem domain.Problem
		if errors.As(err, &problem) {
			switch problem.Message {
			case piAccountUnavailable.Message, piStructuredUnavailable.Message, piUnreachable.Message, piServiceUnknown.Message, piConfigChanged.Message, piEndpointDenied.Message, piModelMismatch.Message, piServiceRejected.Message:
				result.Reason = problem.Message
			}
		} else if errors.Is(err, routeproposal.ErrInvalidProposal) || errors.Is(err, errProtectedModelOutput) {
			result.Reason = "所选模型未返回有效的结构化选人结果"
		}
	}
	p.bindingMu.Lock()
	defer p.bindingMu.Unlock()
	if p.observed == b {
		p.piRouteBinding = b
		p.piRoute = result
	}
}

func (p *piDriver) machinePiChoice() domain.ConnectionModel {
	p.bindingMu.Lock()
	defer p.bindingMu.Unlock()
	if b := p.observed; !p.piModel.Valid() && b != nil && strings.HasPrefix(b.pi().account.baseURL, "http://") {
		return b.pi().account.model
	}
	return p.piModel
}

func (p *piDriver) selectPiMachinePlan(choice domain.ConnectionModel) (piMachinePlan, func() bool, error) {
	binding, _ := p.observedExecutable()
	if binding == nil || !binding.accountReady {
		return piMachinePlan{binding: binding}, nil, piAccountUnavailable
	}
	if binding.pi().account.model != choice {
		return piMachinePlan{binding: binding}, nil, piModelMismatch
	}
	if !piMachineSandboxAvailable() {
		return piMachinePlan{binding: binding}, nil, domain.Unavailable
	}
	plan, err := bindPiMachinePlan(binding)
	if err != nil {
		return plan, nil, err
	}
	current := func() bool {
		observed, _ := p.observedExecutable()
		return observed == plan.binding && p.machinePiChoice() == choice && plan.current()
	}
	return plan, current, nil
}

func runPiMachineModel(ctx context.Context, plan piMachinePlan, current func() bool, req MachineModelRequest,
	options piMachineOptions) (reply MachineModelReply, err error) {
	reply.State = domain.CompactionFailed
	launch, err := preparePiMachineProcess(ctx, ctx, plan, current, req, options)
	if err != nil {
		return reply, err
	}
	if req.requiresBinding() && !launch.kernel {
		launch.release(true)
		return reply, domain.Unavailable
	}
	w, err := startWire(ctx, launch.command, plan.binding.launchGate(req.Bind))
	if err != nil {
		launch.release(true)
		return reply, err
	}
	defer func() {
		if runtime.GOOS == "darwin" || ctx.Err() != nil {
			w.killGroup()
		}
		_, absent, _ := w.finish(nil)
		launch.release(absent)
		if !absent {
			if reply.Dispatched {
				reply.State = domain.CompactionRequested
			}
			err = protocolError
		} else {
			reply.Process = w.identity
		}
	}()
	reply, err = exchangePiMachineModel(w, plan, current, req)
	if err != nil {
		err = fmt.Errorf("Pi 机器推理协议未完成: %w", err)
	}
	return reply, err
}

func piProtectedRoute(plan piMachinePlan, current func() bool, req MachineModelRequest, options piMachineOptions) protectedRouteSetup {
	config := sha256.New()
	for _, value := range []string{req.Instructions, req.Developer, string(req.Schema)} {
		fmt.Fprintf(config, "%d:%s", len(value), value)
	}
	return protectedRouteSetup{
		key: [sha256.Size]byte(config.Sum(nil)),
		prepare: func(lifetime, call context.Context) (routeLaunch, error) {
			return preparePiMachineProcess(call, lifetime, plan, current, req, options)
		},
		bind: plan.binding.launchGate(nil),
		connect: func(w *wire, _ string) (protectedRouteCall, error) {
			session := ""
			return func(req MachineModelRequest) (MachineModelReply, bool, error) {
				reply, err := exchangePiMachineSession(w, plan, current, req, &session)
				if w.ctx.Err() != nil {
					w.killGroup()
				}
				return reply, err == nil, err
			}, nil
		},
	}
}

func bindPiMachinePlan(binding *executableBinding) (piMachinePlan, error) {
	account := binding.pi().account
	plan := piMachinePlan{binding: binding, model: account.model}
	if !binding.selection.Bound() || !binding.current() || !plan.model.Valid() ||
		!filepath.IsAbs(account.source) || len(binding.files) == 0 {
		return plan, domain.Unavailable
	}
	catalog, err := readPiCatalog(account.source)
	if err != nil {
		return plan, domain.Unavailable
	}
	selected, err := catalog.resolve(plan.model)
	if err != nil {
		return plan, err
	}
	api, endpoint := selected.API, selected.BaseURL
	if selected.ID == "" {
		plan.builtinCatalog = true
		api, endpoint = strings.TrimSpace(account.api), strings.TrimSpace(account.baseURL)
		selected.ID = plan.model.Model
		if api == "" || endpoint == "" {
			return plan, domain.Unavailable
		}
	} else {
		if api != piMachineAPI {
			return plan, piStructuredUnavailable
		}
		plan.config = catalog.file
		selected = piMachineEntry{ID: selected.ID, ContextWindow: selected.ContextWindow, MaxTokens: selected.MaxTokens}
	}
	plan.settings = piMachineSettings{BaseURL: endpoint, API: api, Models: []piMachineEntry{selected}}
	if !plan.builtinCatalog && strings.HasPrefix(endpoint, "http://") {
		plan.local, err = account.localGateway(api, endpoint, true)
		if err != nil {
			return plan, err
		}
		if plan.local == nil {
			return plan, piEndpointDenied
		}
		if key := catalog.Providers[plan.model.Provider].APIKey; !strings.HasPrefix(key, "!") && !strings.Contains(key, "$") {
			plan.settings.APIKey = key
		}
	} else {
		if account.config.path != "" && (!account.current() || account.baseURL != endpoint || account.api != api) {
			return plan, piConfigChanged
		}
		plan.destination, err = piModelEgressDestination(endpoint)
		if err != nil {
			return plan, domain.Unavailable
		}
	}
	auth, err := filepath.EvalSymlinks(filepath.Join(account.source, "auth.json"))
	if os.IsNotExist(err) && plan.local != nil && plan.settings.APIKey != "" && plan.current() {
		return plan, nil
	}
	if err != nil {
		return plan, domain.Unavailable
	}
	plan.auth, err = pinPiMachineCredential(auth)
	if err != nil {
		return plan, domain.Unavailable
	}
	if !plan.current() {
		return plan, domain.Unavailable
	}
	return plan, nil
}

func (plan piMachinePlan) current() bool {
	account := plan.binding.pi().account
	if !plan.binding.current() || (account.profile != (piProfile{}) && !account.current()) {
		return false
	}
	source := account.source
	if !plan.builtinCatalog {
		configPath, err := filepath.EvalSymlinks(filepath.Join(source, "models.json"))
		if err != nil || configPath != plan.config.path {
			return false
		}
		config, err := routeAuthIdentity(configPath)
		if err != nil || config != plan.config {
			return false
		}
	}
	authPath, err := filepath.EvalSymlinks(filepath.Join(source, "auth.json"))
	if plan.local != nil && plan.auth.file.path == "" {
		return os.IsNotExist(err)
	}
	if err != nil || authPath != plan.auth.file.path {
		return false
	}
	auth, err := pinPiMachineCredential(authPath)
	return err == nil && auth == plan.auth
}

func (plan piMachinePlan) egressDestination(req *http.Request) string {
	if plan.destination != "" && strings.EqualFold(nativeModelTunnelAddress(req), plan.destination) {
		return plan.destination
	}
	return ""
}

func piMachineModelConfig(plan piMachinePlan, req MachineModelRequest) ([]byte, error) {
	var schema map[string]json.RawMessage
	if json.Unmarshal(req.Schema, &schema) != nil || schema == nil {
		return nil, domain.Invalid
	}
	delete(schema, "$schema")
	model := plan.settings.Models[0]
	model.SamplingParams = map[string]any{"response_format": map[string]any{"type": "json_schema",
		"json_schema": map[string]any{"name": "workspace_proposal", "strict": true, "schema": schema}}}
	plan.settings.Models = []piMachineEntry{model}
	return json.Marshal(map[string]any{"providers": map[string]piMachineSettings{plan.model.Provider: plan.settings}})
}

func piMachineRPCArgs(plan piMachinePlan, req MachineModelRequest) []string {
	systemPrompt := req.Instructions + "\n" + req.Developer
	if plan.builtinCatalog && len(req.Schema) > 0 {
		systemPrompt += "\nReturn only a JSON object matching this JSON Schema, without commentary or code fences.\n" + string(req.Schema)
	}
	return []string{"--mode", "rpc", "--no-session", "--provider", plan.model.Provider, "--model", plan.model.Model,
		"--system-prompt", systemPrompt,
		"--no-tools", "--no-extensions", "--no-mcp", "--no-skills", "--no-prompt-templates", "--no-themes",
		"--no-context-files", "--no-approve", "--offline"}
}

func verifyPiMachineAccount(probe *exec.Cmd, model domain.ConnectionModel) error {
	var account struct{ Provider, Status, AuthType string }
	var output boundedLoginResult
	probe.Stdout, probe.WaitDelay = &output, time.Second
	if err := probe.Run(); err != nil || json.Unmarshal(output.text.Bytes(), &account) != nil ||
		account.Provider != model.Provider || account.Status != "ready" || (account.AuthType != "api_key" && account.AuthType != "oauth") {
		return domain.Unavailable
	}
	return nil
}

type piMachineTokens struct {
	Input, CacheRead, CacheWrite, Output *int64
}

func (u *piMachineTokens) accounting(complete bool) *domain.InferenceAccounting {
	if u == nil || u.Input == nil || u.CacheRead == nil || u.CacheWrite == nil || u.Output == nil ||
		*u.Input < 0 || *u.CacheRead < 0 || *u.CacheWrite < 0 || *u.Output < 0 ||
		*u.Input > math.MaxInt64-*u.CacheRead || *u.Input+*u.CacheRead > math.MaxInt64-*u.CacheWrite {
		return nil
	}
	return &domain.InferenceAccounting{Usage: &domain.Usage{InputTokens: *u.Input + *u.CacheRead + *u.CacheWrite,
		CacheReadTokens: *u.CacheRead, OutputTokens: *u.Output}, CacheWriteTokens: u.CacheWrite, Complete: complete}
}

type piMachineMessage struct {
	Role, Model, Provider, StopReason string
	Content                           json.RawMessage
	Usage                             *piMachineTokens
}

type piMachineFrame struct {
	piFrame
	Messages []piMachineMessage
}

func (f *piMachineFrame) recordInspection(reply *MachineModelReply, model domain.ConnectionModel, settled bool) {
	seen := false
	for _, message := range f.Messages {
		if message.Role != "assistant" {
			continue
		}
		if message.Provider != model.Provider || message.Model != model.Model {
			reply.Model = ""
		}
		if !seen {
			seen = true
			if usage := message.Usage.accounting(settled && reply.Model != "" && message.StopReason == "stop"); usage != nil {
				reply.Accounting = usage
			}
		} else if reply.Accounting != nil {
			reply.Accounting.Complete = false
		}
	}
}

func exchangePiMachineModel(w *wire, plan piMachinePlan, current func() bool, req MachineModelRequest) (MachineModelReply, error) {
	session := ""
	return exchangePiMachineSession(w, plan, current, req, &session)
}

func exchangePiMachineSession(w *wire, plan piMachinePlan, current func() bool,
	req MachineModelRequest, session *string) (reply MachineModelReply, err error) {
	reply = MachineModelReply{State: domain.CompactionFailed}
	if *session != "" {
		data, err := piResponse(w, "new_session", map[string]any{})
		var reset struct{ Cancelled *bool }
		if err != nil || json.Unmarshal(data, &reset) != nil || reset.Cancelled == nil || *reset.Cancelled {
			return reply, protocolError
		}
	}
	rawState, err := piResponse(w, "get_state", map[string]any{})
	var state struct {
		SessionID           string
		SessionFile         string
		IsStreaming         bool
		IsCompacting        bool
		MessageCount        *int
		PendingMessageCount int
		Model               struct{ Provider, ID, API, BaseURL string }
	}
	if err != nil || json.Unmarshal(rawState, &state) != nil || !nativeID.MatchString(state.SessionID) ||
		state.SessionID == *session || state.SessionFile != "" || state.IsStreaming || state.IsCompacting ||
		state.MessageCount == nil || *state.MessageCount != 0 || state.PendingMessageCount != 0 ||
		state.Model.Provider != plan.model.Provider || state.Model.ID != plan.model.Model ||
		state.Model.API != plan.settings.API || state.Model.BaseURL != plan.settings.BaseURL {
		return reply, protocolError
	}
	*session = state.SessionID
	for _, command := range []string{"set_auto_retry", "set_auto_compaction"} {
		if _, err := piResponse(w, command, map[string]any{"enabled": false}); err != nil {
			return reply, err
		}
	}
	model := plan.model.Provider + "/" + plan.model.Model
	if req.requiresBinding() {
		if req.Model != model {
			return reply, piModelMismatch
		}
		if err := req.recheckBinding(w, current); err != nil {
			return reply, err
		}
	} else if !current() {
		return reply, domain.Unavailable
	}
	reply.Dispatched, reply.Model, reply.State = true, model, domain.CompactionRequested
	if gateway := plan.local; gateway != nil {
		gateway.verified.Store(false)
		gateway.failure.Store(nil)
		gateway.active.Store(true)
		defer func() {
			gateway.active.Store(false)
			if failure := gateway.failure.Load(); failure != nil {
				reply.Text = ""
				err = *failure
			} else if err == nil && !gateway.verified.Load() {
				reply.Text = ""
				err = piModelMismatch
			}
			if err != nil && reply.State == domain.CompactionCompleted {
				reply.State = domain.CompactionFailed
			}
		}()
	}
	queryID := "machine-query-" + state.SessionID
	if err := w.send(map[string]string{"id": queryID, "type": "prompt", "message": req.Prompt}); err != nil {
		return reply, err
	}
	var terminal *piMachineFrame
	accepted, settled, observed := false, false, false
	for !accepted || !settled {
		var frame piMachineFrame
		if err := w.read(&frame); err != nil {
			return reply, err
		}
		switch frame.Type {
		case "response":
			if frame.ID != queryID || frame.Command != "prompt" || frame.Success == nil || accepted {
				return reply, protocolError
			}
			if !*frame.Success {
				if !observed && terminal == nil {
					reply.State = domain.CompactionFailed
				}
				return reply, piRejected
			}
			var receipt struct{ Disposition string }
			if json.Unmarshal(frame.Data, &receipt) != nil || receipt.Disposition != "started" {
				return reply, protocolError
			}
			accepted = true
		case "agent_end":
			if terminal != nil || settled {
				return reply, protocolError
			}
			terminal = &frame
			if req.requiresBinding() {
				defer func() { terminal.recordInspection(&reply, plan.model, accepted && settled) }()
			}
		case "message_end":
			observed = true
			if req.requiresBinding() {
				var message piMachineMessage
				if json.Unmarshal(frame.Message, &message) != nil {
					return reply, protocolError
				}
				if message.Role == "assistant" {
					reply.Accounting = message.Usage.accounting(false)
					if message.Model != plan.model.Model || message.Provider != plan.model.Provider {
						reply.Model = ""
						return reply, piModelMismatch
					}
					if message.StopReason != "stop" {
						return reply, errProtectedModelOutput
					}
				}
			}
		case "agent_start", "turn_start", "message_start", "message_update":
			observed = true
		case "agent_settled":
			if terminal == nil || settled || frame.Aborted == nil {
				return reply, protocolError
			}
			if *frame.Aborted {
				reply.State = domain.CompactionFailed
				return reply, domain.Unavailable
			}
			settled = true
		case "tool_execution_start", "tool_execution_update", "tool_execution_end", "extension_ui_request",
			"auto_retry_start", "auto_compaction_start":
			return reply, protocolError
		}
	}
	reply.State = domain.CompactionFailed
	if !current() {
		return reply, domain.Unavailable
	}
	sawAssistant := false
	for _, message := range terminal.Messages {
		switch message.Role {
		case "system", "user":
		case "assistant":
			var content []struct{ Type, Text string }
			if sawAssistant || message.Provider != plan.model.Provider || message.Model != plan.model.Model ||
				message.StopReason != "stop" || json.Unmarshal(message.Content, &content) != nil || len(content) == 0 {
				return reply, errProtectedModelOutput
			}
			var texts []string
			for _, block := range content {
				switch block.Type {
				case "thinking":
				case "text":
					texts = append(texts, block.Text)
				default:
					return reply, errProtectedModelOutput
				}
			}
			if len(texts) != 1 {
				return reply, errProtectedModelOutput
			}
			sawAssistant = true
			reply.Text = texts[0]
			if req.Purpose == MachineModelSummary {
				reply.Accounting = message.Usage.accounting(true)
			}
		default:
			return reply, protocolError
		}
	}
	if strings.TrimSpace(reply.Text) == "" || len(reply.Text) > req.MaxOutput || !utf8.ValidString(reply.Text) {
		return reply, errProtectedModelOutput
	}
	reply.State = domain.CompactionCompleted
	return reply, nil
}
