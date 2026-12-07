package provider

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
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
	"strconv"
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
	binding     *executableBinding
	model       domain.PiModel
	settings    piMachineSettings
	destination string
	config      executableFile
	auth        piMachineCredential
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
	if err != nil || !privateDarwinPiAuth(info) || info.Size() < 1 || info.Size() > maxAuthBytes {
		return piMachineCredential{}, domain.Unavailable
	}
	var before, after unix.Stat_t
	if unix.Fstat(fd, &before) != nil || before.Size != info.Size() {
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
	if !choice.Valid() || !offlineSandboxAvailable() {
		return nil
	}
	binding, _ := p.observedExecutable("pi")
	if binding == nil || !binding.accountReady || binding.piAccount.model != choice {
		return nil
	}
	plan, err := bindPiMachinePlan(binding)
	if err != nil {
		return nil
	}
	return func(ctx context.Context, req protectedModelRequest) (machineModelReply, error) {
		current := func() bool {
			observed, _ := p.observedExecutable("pi")
			return observed == plan.binding && p.piModelChoice() == choice && plan.current()
		}
		return runPiMachineModel(ctx, plan, current, req, options)
	}
}

func bindPiMachinePlan(binding *executableBinding) (piMachinePlan, error) {
	plan := piMachinePlan{binding: binding, model: binding.piAccount.model}
	if !binding.selection.Bound() || !binding.current() || !plan.model.Valid() ||
		!filepath.IsAbs(binding.piAccount.source) || len(binding.files) == 0 {
		return plan, domain.Unavailable
	}
	path, err := filepath.EvalSymlinks(filepath.Join(binding.piAccount.source, "models.json"))
	if err != nil {
		return plan, domain.Unavailable
	}
	plan.config, err = routeAuthIdentity(path)
	if err != nil {
		return plan, domain.Unavailable
	}
	handle, err := unix.Open(path, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return plan, domain.Unavailable
	}
	fd := os.NewFile(uintptr(handle), path)
	defer fd.Close()
	var opened unix.Stat_t
	if err := unix.Fstat(int(fd.Fd()), &opened); err != nil || executableFileFromStat(path, opened) != plan.config {
		return plan, domain.Unavailable
	}
	const maxSettingsBytes = 4 << 20
	raw, err := io.ReadAll(io.LimitReader(fd, maxSettingsBytes+1))
	var settings struct {
		Providers map[string]piMachineSettings `json:"providers"`
	}
	if err != nil || len(raw) > maxSettingsBytes || json.Unmarshal(raw, &settings) != nil ||
		unix.Fstat(int(fd.Fd()), &opened) != nil || executableFileFromStat(path, opened) != plan.config {
		return plan, domain.Unavailable
	}
	source := settings.Providers[plan.model.Provider]
	var selected piMachineEntry
	for _, entry := range source.Models {
		if entry.ID == plan.model.Model {
			if selected.ID != "" {
				return plan, domain.Unavailable
			}
			selected = entry
		}
	}
	if selected.ID == "" {
		return plan, domain.Unavailable
	}
	api, endpoint := source.API, source.BaseURL
	if selected.API != "" {
		api = selected.API
	}
	if selected.BaseURL != "" {
		endpoint = selected.BaseURL
	}
	uri, err := url.Parse(endpoint)
	if err != nil || api != piMachineAPI || uri.Scheme != "https" || uri.Hostname() == "" || uri.User != nil ||
		(uri.Port() != "" && uri.Port() != "443") || uri.RawQuery != "" || uri.ForceQuery || uri.Fragment != "" {
		return plan, domain.Unavailable
	}
	selected.API, selected.BaseURL, selected.SamplingParams = "", "", nil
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
	configPath, err := filepath.EvalSymlinks(filepath.Join(source, "models.json"))
	if err != nil || configPath != plan.config.path {
		return false
	}
	config, err := routeAuthIdentity(configPath)
	if err != nil || config != plan.config {
		return false
	}
	authPath, err := filepath.EvalSymlinks(filepath.Join(source, "auth.json"))
	if err != nil || authPath != plan.auth.file.path {
		return false
	}
	auth, err := pinPiMachineCredential(authPath)
	return err == nil && auth == plan.auth
}

func runPiMachineModel(ctx context.Context, plan piMachinePlan, current func() bool, req protectedModelRequest,
	options piMachineOptions) (reply machineModelReply, err error) {
	reply.state = domain.CompactionFailed
	if !current() || ctx.Err() != nil {
		return reply, domain.Unavailable
	}
	root, err := os.MkdirTemp("/private/tmp", "aw-machine-pi-")
	if err != nil {
		return reply, err
	}
	defer os.RemoveAll(root)
	cwd, tmp := filepath.Join(root, "empty"), filepath.Join(root, "tmp")
	for _, folder := range []string{cwd, tmp} {
		if err := os.Mkdir(folder, 0700); err != nil {
			return reply, err
		}
	}
	home, auth, _, cleanHome, err := prepareDarwinNativePiHome(root, plan.binding.piAccount.source)
	if err != nil {
		return reply, err
	}
	defer cleanHome()
	if auth != plan.auth.file.path || !current() {
		return reply, domain.Unavailable
	}
	var schema map[string]json.RawMessage
	if json.Unmarshal(req.schema, &schema) != nil || schema == nil {
		return reply, domain.Invalid
	}
	delete(schema, "$schema")
	model := plan.settings.Models[0]
	model.SamplingParams = map[string]any{"response_format": map[string]any{"type": "json_schema",
		"json_schema": map[string]any{"name": "workspace_proposal", "strict": true, "schema": schema}}}
	plan.settings.Models = []piMachineEntry{model}
	modelConfig, err := json.Marshal(map[string]any{"providers": map[string]piMachineSettings{plan.model.Provider: plan.settings}})
	if err != nil {
		return reply, err
	}
	if err := os.WriteFile(filepath.Join(home, "models.json"), modelConfig, 0400); err != nil {
		return reply, err
	}
	executable := plan.binding.files[0].path
	environment := []string{"PATH=/usr/bin:/bin", "LC_ALL=C", "HOME=" + home, "TMPDIR=" + tmp,
		"PI_CODING_AGENT_DIR=" + home, "PI_OFFLINE=1", "DO_NOT_TRACK=1"}
	probeProfile := filepath.Join(root, "probe.sb")
	if err := writePiMachineProfile(probeProfile, root, home, tmp, plan, ""); err != nil {
		return reply, err
	}
	probeCtx, stopProbe := context.WithTimeout(ctx, probeTimeout)
	probe := exec.CommandContext(probeCtx, routeSandbox, "-f", probeProfile, executable, "auth", "check", "--provider",
		plan.model.Provider, "--model", plan.model.Model, "--json", "--no-refresh")
	probe.Dir, probe.Env, probe.WaitDelay = cwd, environment, time.Second
	var account struct{ Provider, Status, AuthType string }
	var output boundedLoginResult
	probe.Stdout = &output
	probeErr := probe.Run()
	stopProbe()
	if probeErr != nil || json.Unmarshal(output.text.Bytes(), &account) != nil || account.Provider != plan.model.Provider ||
		account.Status != "ready" || account.AuthType != "api_key" || !current() {
		return reply, fmt.Errorf("Pi 机器推理的本地账户探测未通过: %w", domain.Unavailable)
	}

	cert, ca, err := nativeControlTLS()
	if err != nil {
		return reply, err
	}
	caPath := filepath.Join(root, "proxy-ca.pem")
	if err := os.WriteFile(caPath, append(ca, options.modelCA...), 0400); err != nil {
		return reply, err
	}
	listener, err := newDarwinLoopbackListener()
	if err != nil {
		return reply, err
	}
	if options.dial == nil {
		options.dial = nativeModelDialer()
	}
	proxy := modelEgressOnListener(ctx, tls.NewListener(listener, &tls.Config{
		Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12,
	}), "", func(r *http.Request) string {
		if source := nativeModelTunnelAddress(r); strings.EqualFold(source, plan.destination) {
			return plan.destination
		}
		return ""
	}, options.dial)
	defer proxy.Close()
	address := listener.Addr().String()
	modelProfile := filepath.Join(root, "model.sb")
	if err := writePiMachineProfile(modelProfile, root, home, tmp, plan, address); err != nil {
		return reply, err
	}
	proxyURL := "https://" + address
	command := exec.Command(routeSandbox, "-f", modelProfile, executable, "--mode", "rpc", "--no-session",
		"--provider", plan.model.Provider, "--model", plan.model.Model, "--system-prompt", req.instructions+"\n"+req.developer,
		"--no-tools", "--no-extensions", "--no-mcp", "--no-skills", "--no-prompt-templates", "--no-themes",
		"--no-context-files", "--no-approve", "--offline")
	command.Dir = cwd
	command.Env = append(environment, "HTTPS_PROXY="+proxyURL, "HTTP_PROXY="+proxyURL, "NODE_EXTRA_CA_CERTS="+caPath)
	w, err := startWire(ctx, command, plan.binding.launchGate(nil))
	if err != nil {
		return reply, err
	}
	defer func() {
		killProtectedModelProcess(w)
		if _, absent, _ := w.finish(nil); !absent {
			if reply.provider != "" {
				reply.state = domain.CompactionRequested
			}
			err = protocolError
		}
	}()
	reply, err = exchangePiMachineModel(w, plan, current, req)
	if err != nil {
		return reply, fmt.Errorf("Pi 机器推理协议未完成: %w", err)
	}
	return reply, err
}

func writePiMachineProfile(path, root, home, tmp string, plan piMachinePlan, proxy string) error {
	policy := strings.Builder{}
	policy.WriteString("(version 1)\n(deny default)\n(allow process-info* (target same-sandbox))\n")
	policy.WriteString("(allow sysctl-read)\n(allow file-read-metadata)\n(allow process-fork)\n")
	files := []string{"/", "/System/Volumes/Data", "/dev/null", "/dev/random", "/dev/urandom"}
	for _, file := range plan.binding.files {
		files = append(files, file.path)
	}
	files = append(files, plan.auth.file.path)
	darwinFileRule(&policy, "allow", "process-exec", "literal", []string{plan.binding.files[0].path})
	darwinFileRule(&policy, "allow", "file-read*", "subpath", []string{
		root, home, "/System/Library", "/Library/Apple/System/Library", "/usr/lib", "/usr/share/icu", "/private/etc", "/etc",
	})
	darwinFileRule(&policy, "allow", "file-read*", "literal", files)
	darwinFileRule(&policy, "allow", "file-write*", "subpath", []string{home, tmp})
	darwinFileRule(&policy, "allow", "file-write*", "literal", []string{"/dev/null"})
	darwinFileRule(&policy, "deny", "file-write*", "literal", []string{plan.auth.file.path, filepath.Join(home, "auth.json"), filepath.Join(home, "models.json")})
	if proxy != "" {
		endpoint, err := netip.ParseAddrPort(proxy)
		if err != nil || endpoint.Addr() != netip.AddrFrom4([4]byte{127, 0, 0, 1}) || endpoint.Port() == 0 {
			return domain.Unavailable
		}
		policy.WriteString(`(allow network-outbound (remote ip "localhost:` + strconv.Itoa(int(endpoint.Port())) + `"))` + "\n")
	}
	return os.WriteFile(path, []byte(policy.String()), 0400)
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
	reply := machineModelReply{state: domain.CompactionFailed}
	rawState, err := piResponse(w, "get_state", map[string]any{})
	var state struct {
		SessionID    string
		IsStreaming  bool
		IsCompacting bool
		MessageCount int
		Model        struct{ Provider, ID, API, BaseURL string }
	}
	if err != nil || json.Unmarshal(rawState, &state) != nil || !nativeID.MatchString(state.SessionID) ||
		state.IsStreaming || state.IsCompacting || state.MessageCount != 0 || state.Model.Provider != plan.model.Provider ||
		state.Model.ID != plan.model.Model || state.Model.API != plan.settings.API || state.Model.BaseURL != plan.settings.BaseURL {
		return reply, protocolError
	}
	for _, command := range []string{"set_auto_retry", "set_auto_compaction"} {
		if _, err := piResponse(w, command, map[string]any{"enabled": false}); err != nil {
			return reply, err
		}
	}
	if !current() {
		return reply, domain.Unavailable
	}
	reply.provider, reply.model, reply.state = "pi", plan.model.Provider+"/"+plan.model.Model, domain.CompactionRequested
	const queryID = "machine-query"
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
				message.StopReason != "stop" || json.Unmarshal(message.Content, &content) != nil || len(content) != 1 ||
				content[0].Type != "text" {
				return reply, errProtectedModelOutput
			}
			sawAssistant = true
			reply.text = content[0].Text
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
