//go:build darwin || linux

package provider

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"

	"agentworkspace/internal/domain"
	"golang.org/x/sys/unix"
)

const piMachineAPI = "openai-completions"

type piMachineSettings struct {
	BaseURL string           `json:"baseUrl"`
	API     string           `json:"api"`
	Models  []piMachineEntry `json:"models"`
}

type piMachineEntry struct {
	ID             string         `json:"id"`
	BaseURL        string         `json:"baseUrl,omitempty"`
	API            string         `json:"api,omitempty"`
	ContextWindow  int            `json:"contextWindow,omitempty"`
	MaxTokens      int            `json:"maxTokens,omitempty"`
	SamplingParams map[string]any `json:"samplingParams,omitempty"`
}

type piMachinePlan struct {
	binding        *executableBinding
	model          domain.PiModel
	settings       piMachineSettings
	destination    string
	config         executableFile
	auth           piMachineCredential
	builtinCatalog bool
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

func (p *Provider) piMachineModel(choice domain.PiModel, options piMachineOptions) machineModelRun {
	plan, current, ok := p.selectPiMachinePlan(choice)
	if !ok {
		return nil
	}
	return func(ctx context.Context, req protectedModelRequest) (machineModelReply, error) {
		return runPiMachineModel(ctx, plan, current, req, options)
	}
}

func (p *Provider) selectPiMachinePlan(choice domain.PiModel) (piMachinePlan, func() bool, bool) {
	if !choice.Valid() || !piMachineSandboxAvailable() {
		return piMachinePlan{}, nil, false
	}
	binding, _ := p.observedExecutable("pi")
	if binding == nil || !binding.accountReady || binding.piAccount.model != choice {
		return piMachinePlan{}, nil, false
	}
	plan, err := bindPiMachinePlan(binding)
	if err != nil {
		return piMachinePlan{}, nil, false
	}
	current := func() bool {
		observed, _ := p.observedExecutable("pi")
		return observed == plan.binding && p.piModelChoice() == choice && plan.current()
	}
	return plan, current, true
}

func runPiMachineModel(ctx context.Context, plan piMachinePlan, current func() bool, req protectedModelRequest,
	options piMachineOptions) (reply machineModelReply, err error) {
	reply.state = domain.CompactionFailed
	launch, err := preparePiMachineProcess(ctx, ctx, plan, current, req, options)
	if err != nil {
		return reply, err
	}
	w, err := startWire(ctx, launch.command, plan.binding.launchGate(req.bind))
	if err != nil {
		launch.release(true)
		return reply, err
	}
	defer func() {
		if runtime.GOOS == "darwin" || ctx.Err() != nil {
			killProtectedModelProcess(w)
		}
		_, absent, _ := w.finish(nil)
		launch.release(absent)
		if !absent {
			if reply.provider != "" {
				reply.state = domain.CompactionRequested
			}
			err = protocolError
		} else {
			reply.process = w.identity
		}
	}()
	reply, err = exchangePiMachineModel(w, plan, current, req)
	if err != nil {
		err = fmt.Errorf("Pi 机器推理协议未完成: %w", err)
	}
	return reply, err
}

func piProtectedRoute(plan piMachinePlan, current func() bool, req protectedModelRequest, options piMachineOptions) protectedRouteSetup {
	config := sha256.New()
	for _, value := range []string{req.instructions, req.developer, string(req.schema)} {
		fmt.Fprintf(config, "%d:%s", len(value), value)
	}
	return protectedRouteSetup{
		key: protectedRouteKey{provider: "pi", config: [sha256.Size]byte(config.Sum(nil))},
		prepare: func(lifetime, call context.Context) (routeLaunch, error) {
			return preparePiMachineProcess(call, lifetime, plan, current, req, options)
		},
		bind: plan.binding.launchGate(nil),
		connect: func(w *wire, _ string) (protectedRouteCall, error) {
			session := ""
			return func(req protectedModelRequest) (machineModelReply, bool, error) {
				reply, err := exchangePiMachineSession(w, plan, current, req, &session)
				if w.ctx.Err() != nil {
					killProtectedModelProcess(w)
				}
				return reply, err == nil, err
			}, nil
		},
	}
}

func bindPiMachinePlan(binding *executableBinding) (piMachinePlan, error) {
	plan := piMachinePlan{binding: binding, model: binding.piAccount.model}
	if !binding.selection.Bound() || !binding.current() || !plan.model.Valid() ||
		!filepath.IsAbs(binding.piAccount.source) || len(binding.files) == 0 {
		return plan, domain.Unavailable
	}
	var selected piMachineEntry
	var source piMachineSettings
	foundInModelsJSON := false

	if path, err := filepath.EvalSymlinks(filepath.Join(binding.piAccount.source, "models.json")); err == nil {
		plan.config, err = routeAuthIdentity(path)
		if err != nil {
			return plan, domain.Unavailable
		}
		handle, err := unix.Open(path, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
		if err != nil {
			return plan, domain.Unavailable
		}
		fd := os.NewFile(uintptr(handle), path)
		var opened unix.Stat_t
		fstatErr := unix.Fstat(int(fd.Fd()), &opened)
		const maxSettingsBytes = 4 << 20
		raw, readErr := io.ReadAll(io.LimitReader(fd, maxSettingsBytes+1))
		_ = fd.Close()
		var settings struct {
			Providers map[string]piMachineSettings `json:"providers"`
		}
		if fstatErr != nil || executableFileFromStat(path, opened) != plan.config ||
			readErr != nil || len(raw) > maxSettingsBytes || json.Unmarshal(raw, &settings) != nil {
			return plan, domain.Unavailable
		}
		source = settings.Providers[plan.model.Provider]
		for _, entry := range source.Models {
			if entry.ID == plan.model.Model {
				if selected.ID != "" {
					return plan, domain.Unavailable
				}
				selected = entry
			}
		}
		foundInModelsJSON = selected.ID != ""
	} else if !os.IsNotExist(err) {
		return plan, domain.Unavailable
	}

	var api, endpoint string
	if foundInModelsJSON {
		api, endpoint = source.API, source.BaseURL
		if selected.API != "" {
			api = selected.API
		}
		if selected.BaseURL != "" {
			endpoint = selected.BaseURL
		}
		if api != piMachineAPI {
			return plan, domain.Unavailable
		}
		selected.API, selected.BaseURL, selected.SamplingParams = "", "", nil
	} else {
		plan.config = executableFile{}
		api = strings.TrimSpace(binding.piAccount.api)
		endpoint = strings.TrimSpace(binding.piAccount.baseURL)
		if api == "" || endpoint == "" {
			return plan, domain.Unavailable
		}
		plan.builtinCatalog = true
		selected = piMachineEntry{ID: plan.model.Model}
	}

	uri, err := url.Parse(endpoint)
	if err != nil || uri.Scheme != "https" || uri.Hostname() == "" || uri.User != nil ||
		(uri.Port() != "" && uri.Port() != "443") || uri.RawQuery != "" || uri.ForceQuery || uri.Fragment != "" {
		return plan, domain.Unavailable
	}
	plan.settings = piMachineSettings{BaseURL: endpoint, API: api, Models: []piMachineEntry{selected}}
	plan.destination = net.JoinHostPort(strings.ToLower(uri.Hostname()), "443")
	if _, err := netip.ParseAddr(uri.Hostname()); err == nil && !nativeModelPublicAddress(plan.destination) {
		return plan, domain.Unavailable
	}
	auth, err := filepath.EvalSymlinks(filepath.Join(binding.piAccount.source, "auth.json"))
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
	if !plan.binding.current() {
		return false
	}
	source := plan.binding.piAccount.source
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
	if err != nil || authPath != plan.auth.file.path {
		return false
	}
	auth, err := pinPiMachineCredential(authPath)
	return err == nil && auth == plan.auth
}

func (plan piMachinePlan) egressDestination(req *http.Request) string {
	if strings.EqualFold(nativeModelTunnelAddress(req), plan.destination) {
		return plan.destination
	}
	return ""
}

func piMachineModelConfig(plan piMachinePlan, req protectedModelRequest) ([]byte, error) {
	var schema map[string]json.RawMessage
	if json.Unmarshal(req.schema, &schema) != nil || schema == nil {
		return nil, domain.Invalid
	}
	delete(schema, "$schema")
	model := plan.settings.Models[0]
	model.SamplingParams = map[string]any{"response_format": map[string]any{"type": "json_schema",
		"json_schema": map[string]any{"name": "workspace_proposal", "strict": true, "schema": schema}}}
	plan.settings.Models = []piMachineEntry{model}
	return json.Marshal(map[string]any{"providers": map[string]piMachineSettings{plan.model.Provider: plan.settings}})
}

func piMachineRPCArgs(plan piMachinePlan, req protectedModelRequest) []string {
	systemPrompt := req.instructions + "\n" + req.developer
	if plan.builtinCatalog && len(req.schema) > 0 {
		systemPrompt += "\nOutput ONLY valid JSON matching this JSON Schema (no markdown fences, no commentary):\n" + string(req.schema)
	}
	return []string{"--mode", "rpc", "--no-session", "--provider", plan.model.Provider, "--model", plan.model.Model,
		"--system-prompt", systemPrompt,
		"--no-tools", "--no-extensions", "--no-mcp", "--no-skills", "--no-prompt-templates", "--no-themes",
		"--no-context-files", "--no-approve", "--offline"}
}

func verifyPiMachineAccount(probe *exec.Cmd, model domain.PiModel) error {
	var account struct{ Provider, Status, AuthType string }
	var output boundedLoginResult
	probe.Stdout, probe.WaitDelay = &output, time.Second
	if err := probe.Run(); err != nil || json.Unmarshal(output.text.Bytes(), &account) != nil ||
		account.Provider != model.Provider || account.Status != "ready" || (account.AuthType != "api_key" && account.AuthType != "oauth") {
		return domain.Unavailable
	}
	return nil
}

type piMachineFrame struct {
	piFrame
	Messages []struct {
		Role, Model, Provider, StopReason string
		Content                           json.RawMessage
		Usage                             *struct{ Input, CacheRead, CacheWrite, Output *int64 }
	}
}

func exchangePiMachineModel(w *wire, plan piMachinePlan, current func() bool, req protectedModelRequest) (machineModelReply, error) {
	session := ""
	return exchangePiMachineSession(w, plan, current, req, &session)
}

func exchangePiMachineSession(w *wire, plan piMachinePlan, current func() bool,
	req protectedModelRequest, session *string) (machineModelReply, error) {
	reply := machineModelReply{state: domain.CompactionFailed}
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
	if !current() {
		return reply, domain.Unavailable
	}
	reply.provider, reply.model, reply.state = "pi", plan.model.Provider+"/"+plan.model.Model, domain.CompactionRequested
	queryID := "machine-query-" + state.SessionID
	if err := w.send(map[string]string{"id": queryID, "type": "prompt", "message": req.prompt}); err != nil {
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
					reply.state = domain.CompactionFailed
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
		case "agent_start", "turn_start", "message_start", "message_end", "message_update":
			observed = true
		case "agent_settled":
			if terminal == nil || settled || frame.Aborted == nil {
				return reply, protocolError
			}
			if *frame.Aborted {
				reply.state = domain.CompactionFailed
				return reply, domain.Unavailable
			}
			settled = true
		case "tool_execution_start", "tool_execution_update", "tool_execution_end", "extension_ui_request",
			"auto_retry_start", "auto_compaction_start":
			return reply, protocolError
		}
	}
	reply.state = domain.CompactionFailed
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
			reply.text = texts[0]
			if u := message.Usage; req.account && u != nil && u.Input != nil && u.CacheRead != nil && u.CacheWrite != nil && u.Output != nil &&
				*u.Input >= 0 && *u.CacheRead >= 0 && *u.CacheWrite >= 0 && *u.Output >= 0 &&
				*u.Input <= math.MaxInt64-*u.CacheRead && *u.Input+*u.CacheRead <= math.MaxInt64-*u.CacheWrite {
				reply.accounting = &domain.InferenceAccounting{Usage: &domain.Usage{InputTokens: *u.Input + *u.CacheRead + *u.CacheWrite,
					CacheReadTokens: *u.CacheRead, OutputTokens: *u.Output}, CacheWriteTokens: u.CacheWrite, Complete: true}
			}
		default:
			return reply, protocolError
		}
	}
	if strings.TrimSpace(reply.text) == "" || len(reply.text) > req.maxOutput || !utf8.ValidString(reply.text) {
		return reply, errProtectedModelOutput
	}
	reply.state = domain.CompactionCompleted
	return reply, nil
}
