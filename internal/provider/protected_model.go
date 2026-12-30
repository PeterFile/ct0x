package provider

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"strings"
	"time"
	"unicode/utf8"

	"agentworkspace/internal/domain"
)

const protectedModelInterrupt = 150 * time.Millisecond

var errProtectedModelOutput = errors.New("受限模型未返回唯一有效文本")

type routeLaunch struct {
	command          *exec.Cmd
	sealBrowserLogin func() bool
	authorizeBrowser func() bool
	dir              string
	current          func() bool
	cleanup          func()
	stop             func()
	kernel           bool
}

func (l routeLaunch) release(stopped bool) {
	if l.stop != nil {
		l.stop()
	}
	if stopped {
		l.cleanup()
	}
}

func (p *codexDriver) MachineModelPriority() int {
	return 1
}

func (p *codexDriver) RunMachineModel(ctx context.Context, req MachineModelRequest) (MachineModelReply, error) {
	switch req.Purpose {
	case MachineModelRoute:
		return p.routes.run(ctx, req, codexProtectedRoute(p.prepareProtectedModel))
	case MachineModelSummary, MachineModelInspection, MachineModelNaming:
		text, turn, err := executeProtectedModel(ctx, p.prepareProtectedModel, req)
		return codexMachineModelResult(text, turn, err)
	default:
		return MachineModelReply{State: domain.CompactionFailed}, domain.Invalid
	}
}

func codexMachineModelResult(text string, turn protectedModelTurn, err error) (MachineModelReply, error) {
	reply := MachineModelReply{Text: text, Accounting: turn.accounting(), State: domain.CompactionFailed, Process: turn.process, Dispatched: turn.dispatched}
	if turn.id != "" && !turn.modelUnknown {
		reply.Model = turn.model
	}
	if err == nil {
		reply.State = domain.CompactionCompleted
		return reply, nil
	}
	if turn.exitUnverified && turn.dispatched && !turn.rejected {
		reply.State = domain.CompactionRequested
		return reply, err
	}
	switch turn.finalStatus() {
	case "completed", "failed", "interrupted":
	default:
		if turn.dispatched && !turn.rejected {
			reply.State = domain.CompactionRequested
		}
	}
	return reply, err
}

func codexProtectedRoute(prepare func(context.Context) (routeLaunch, error)) protectedRouteSetup {
	return protectedRouteSetup{
		prepare: func(lifetime, _ context.Context) (routeLaunch, error) {
			return prepare(lifetime)
		},
		connect: func(w *wire, dir string) (protectedRouteCall, error) {
			protocol := &codexProtocol{w: w}
			if err := protocol.initialize(); err != nil {
				return nil, err
			}
			if err := confirmRouteHasNoExecutionEnvironment(protocol); err != nil {
				return nil, err
			}
			used := make(map[string]struct{})
			return func(req MachineModelRequest) (MachineModelReply, bool, error) {
				var turn protectedModelTurn
				text, err := runProtectedModelTurn(protocol, &turn, dir, req, used)
				if w.ctx.Err() != nil {
					interruptProtectedModel(protocol, turn)
				}
				var response struct{ Status string }
				keep := false
				if err == nil {
					used[turn.thread] = struct{}{}
					result, releaseErr := protocol.call("thread/unsubscribe", map[string]string{"threadId": turn.thread}, nil)
					keep = releaseErr == nil && json.Unmarshal(result, &response) == nil && response.Status == "unsubscribed"
				}
				reply, err := codexMachineModelResult(text, turn, err)
				return reply, keep, err
			}, nil
		},
	}
}

func executeProtectedModel(ctx context.Context, prepare func(context.Context) (routeLaunch, error), request MachineModelRequest) (text string, turn protectedModelTurn, err error) {
	turn.account = request.Purpose == MachineModelSummary || request.requiresBinding()
	if err := ctx.Err(); err != nil {
		return "", turn, err
	}
	launcher, err := prepare(ctx)
	if err != nil {
		return "", turn, err
	}
	defer func() {
		launcher.release(!turn.exitUnverified)
	}()
	if request.requiresBinding() {
		if !launcher.kernel || request.Purpose == MachineModelInspection && request.Model == "" || request.Bind == nil {
			return "", turn, domain.Unavailable
		}
		turn.inspectionCurrent = launcher.current
		if request.browser != nil {
			request.browser.seal = launcher.sealBrowserLogin
			request.browser.authorize = launcher.authorizeBrowser
		}
	}
	if !launcher.current() {
		return "", turn, domain.Unavailable
	}
	wire, err := startWire(ctx, launcher.command, request.Bind)
	if err != nil {
		return "", turn, err
	}
	protocol := &codexProtocol{w: wire}
	defer func() {
		if ctx.Err() != nil {
			interruptProtectedModel(protocol, turn)
		}
		stop := context.AfterFunc(ctx, wire.killGroup)
		defer stop()
		_, absent, _ := wire.finish(nil)
		if launcher.kernel {
			if absent {
				turn.process = wire.identity
			} else {
				turn.exitUnverified = true
				if turn.dispatched && !turn.rejected {
					err = protocolError
				}
			}
		}
	}()
	text, err = runProtectedModel(protocol, &turn, launcher.dir, request)
	if err == nil && !launcher.current() {
		err = domain.Unavailable
	}
	return text, turn, err
}

type protectedModelTurn struct {
	thread, id, model    string
	terminal             *codexTurn
	dispatched, rejected bool
	account              bool
	inspectionCurrent    func() bool
	usage                *domain.Usage
	cacheWrite           *int64
	usageIncomplete      bool
	modelUnknown         bool
	exitUnverified       bool
	process              domain.ProcessIdentity
	early                []protectedModelObservation
}

type protectedModelObservation struct {
	turn       string
	total      *domain.Usage
	cacheWrite *int64
	rerouted   bool
}

func runProtectedModel(protocol *codexProtocol, turn *protectedModelTurn, dir string, request MachineModelRequest) (string, error) {
	if err := protocol.initialize(); err != nil {
		return "", err
	}
	if err := confirmRouteHasNoExecutionEnvironment(protocol); err != nil {
		return "", err
	}
	return runProtectedModelTurn(protocol, turn, dir, request, nil)
}

func runProtectedModelTurn(protocol *codexProtocol, turn *protectedModelTurn, dir string, request MachineModelRequest, used map[string]struct{}) (string, error) {
	if err := confirmProtectedModelAccount(protocol); err != nil {
		return "", err
	}
	start := map[string]any{
		"cwd": dir, "ephemeral": true,
		"environments": []any{}, "baseInstructions": request.Instructions,
		"developerInstructions": request.Developer,
	}
	if request.browser != nil {
		start["allowProviderModelFallback"] = false
	}
	if request.requiresBinding() && request.Model != "" {
		start["model"] = request.Model
	}
	data, err := protocol.call("thread/start", start, nil)
	if err != nil {
		return "", err
	}
	var started struct {
		Model, ModelProvider string
		Sandbox              struct {
			Type          string
			NetworkAccess *bool
		}
		Thread struct {
			ID, Model, CWD string
			Ephemeral      *bool
			Environments   *[]json.RawMessage
			Status         struct{ Type string }
		}
	}
	expectedProvider := "openai"
	if request.browser != nil {
		expectedProvider = browserModelProvider
	}
	if json.Unmarshal(data, &started) != nil || !nativeID.MatchString(started.Thread.ID) ||
		started.Model == "" || started.Model != strings.TrimSpace(started.Model) || strings.ContainsAny(started.Model, "\r\n\t\x00") ||
		started.Thread.Model != started.Model || started.ModelProvider != expectedProvider ||
		(request.requiresBinding() && request.Model != "" && started.Model != request.Model) ||
		started.Thread.Ephemeral == nil || !*started.Thread.Ephemeral || started.Thread.CWD != dir ||
		started.Thread.Environments == nil || len(*started.Thread.Environments) != 0 || started.Thread.Status.Type != "idle" ||
		started.Sandbox.Type != "readOnly" || started.Sandbox.NetworkAccess == nil || *started.Sandbox.NetworkAccess {
		return "", protocolError
	}
	if _, alreadyUsed := used[started.Thread.ID]; alreadyUsed {
		return "", protocolError
	}
	turn.thread, turn.model = started.Thread.ID, started.Model
	var schema map[string]json.RawMessage
	if json.Unmarshal(request.Schema, &schema) != nil {
		return "", protocolError
	}
	delete(schema, "$schema")
	if err := protocol.w.ctx.Err(); err != nil {
		return "", err
	}
	if err := request.recheckBinding(protocol.w, turn.inspectionCurrent); err != nil {
		return "", err
	}
	var response codexFrame
	if request.browser != nil {
		response, err = request.browser.start(protocol, turn)
	} else {
		turn.dispatched = true
		response, err = protocol.callResponse("turn/start", map[string]any{
			"threadId": turn.thread, "input": []any{map[string]any{"type": "text", "text": request.Prompt}},
			"environments": []any{}, "outputSchema": schema,
		}, turn.consume)
	}
	if err != nil {
		return "", err
	}
	var accepted struct{ Turn codexTurn }
	if len(response.Error) != 0 {
		turn.rejected = turn.terminal == nil && len(turn.early) == 0 && knownModelRejection(response)
		return "", protocolError
	}
	if json.Unmarshal(response.Result, &accepted) != nil || !nativeID.MatchString(accepted.Turn.ID) || accepted.Turn.Status != "inProgress" ||
		(turn.terminal != nil && accepted.Turn.ID != turn.terminal.ID) {
		return "", protocolError
	}
	turn.id = accepted.Turn.ID
	turn.acceptedObservations()
	if request.browser != nil {
		if err := request.browser.accept(); err != nil {
			return "", err
		}
	}
	for turn.terminal == nil {
		var frame codexFrame
		if err := protocol.w.read(&frame); err != nil {
			return "", err
		}
		if frame.ID != nil && frame.Method != "" {
			if err := protocol.w.send(map[string]any{"id": frame.ID, "error": map[string]any{
				"code": -32601, "message": "受限模型不执行工具",
			}}); err != nil {
				return "", err
			}
			continue
		}
		if err := turn.consume(frame); err != nil {
			return "", err
		}
	}
	return turn.output(request.MaxOutput)
}

func confirmRouteHasNoExecutionEnvironment(protocol *codexProtocol) error {
	frame, err := protocol.callResponse("environment/info", map[string]string{"environmentId": "local"}, nil)
	if err != nil {
		return err
	}
	var unavailable struct {
		Code    int
		Message string
	}
	if len(frame.Result) != 0 || json.Unmarshal(frame.Error, &unavailable) != nil ||
		unavailable.Code != -32600 || unavailable.Message != "unknown environment id `local`" {
		return protocolError
	}
	return nil
}

func confirmProtectedModelAccount(protocol *codexProtocol) error {
	data, err := protocol.call("account/read", map[string]bool{"refreshToken": false}, nil)
	if err != nil {
		return err
	}
	var status struct {
		Account            *struct{ Type string }
		RequiresOpenaiAuth *bool
	}
	if json.Unmarshal(data, &status) != nil || status.RequiresOpenaiAuth == nil || !*status.RequiresOpenaiAuth ||
		status.Account == nil || status.Account.Type != "chatgpt" {
		return domain.Unavailable
	}
	return nil
}

func (t *protectedModelTurn) consume(frame codexFrame) error {
	switch frame.Method {
	case "item/started", "item/completed", "turn/completed":
	case "thread/tokenUsage/updated", "model/rerouted":
		if !t.account {
			return nil
		}
	default:
		return nil
	}
	var e codexEvent
	if !utf8.Valid(frame.Params) || json.Unmarshal(frame.Params, &e) != nil {
		return protocolError
	}
	if e.ThreadID != t.thread {
		return nil
	}
	switch frame.Method {
	case "thread/tokenUsage/updated":
		observation := protectedModelObservation{turn: e.TurnID}
		if total := e.TokenUsage.Total; total != nil {
			observation.total, observation.cacheWrite = total.observation(), total.CacheWriteInputTokens
		}
		t.recordObservation(observation)
		return nil
	case "model/rerouted":
		if t.inspectionCurrent != nil && !nativeID.MatchString(e.TurnID) {
			t.modelUnknown = true
		}
		t.recordObservation(protectedModelObservation{turn: e.TurnID, rerouted: true})
		return nil
	}
	if frame.Method != "turn/completed" {
		if !routeItemType(e.Item.Type) {
			return protocolError
		}
		return nil
	}
	if e.Turn == nil || !nativeID.MatchString(e.Turn.ID) || t.terminal != nil ||
		(e.TurnID != "" && e.TurnID != e.Turn.ID) || (t.id != "" && t.id != e.Turn.ID) {
		return protocolError
	}
	t.terminal = e.Turn
	return nil
}

func knownModelRejection(frame codexFrame) bool {
	var failure struct{ Code int }
	if len(frame.Result) != 0 || json.Unmarshal(frame.Error, &failure) != nil {
		return false
	}
	switch failure.Code {
	case -32600, -32601, -32602:
		return true
	}
	return false
}

func (t *protectedModelTurn) finalStatus() string {
	if t.terminal != nil && t.id != "" && t.terminal.ID == t.id {
		return t.terminal.Status
	}
	return ""
}

func (t *protectedModelTurn) recordObservation(event protectedModelObservation) {
	if !nativeID.MatchString(event.turn) {
		return
	}
	if t.id == "" {
		if len(t.early) < 32 {
			t.early = append(t.early, event)
		} else {
			t.usageIncomplete, t.modelUnknown = true, true
		}
		return
	}
	if event.turn != t.id {
		return
	}
	if event.rerouted {
		t.modelUnknown = true
		return
	}
	if event.total == nil {
		t.usageIncomplete = true
		return
	}
	if prior := t.usage; prior != nil && (event.total.InputTokens < prior.InputTokens ||
		event.total.CacheReadTokens < prior.CacheReadTokens || event.total.OutputTokens < prior.OutputTokens) {
		t.usageIncomplete = true
		return
	}
	t.usage = event.total
	if written := event.cacheWrite; written != nil && (*written < 0 || *written > t.usage.InputTokens ||
		(t.cacheWrite != nil && *written < *t.cacheWrite)) {
		t.cacheWrite = nil
		t.usageIncomplete = true
		return
	}
	t.cacheWrite = event.cacheWrite
}

func (t *protectedModelTurn) acceptedObservations() {
	for _, event := range t.early {
		t.recordObservation(event)
	}
	t.early = nil
}

func (t *protectedModelTurn) accounting() *domain.InferenceAccounting {
	if t.usage == nil {
		return nil
	}
	return &domain.InferenceAccounting{
		Usage: t.usage, CacheWriteTokens: t.cacheWrite, Complete: t.finalStatus() == "completed" && !t.usageIncomplete,
	}
}

func routeItemType(kind string) bool {
	switch kind {
	case "agentMessage", "reasoning", "userMessage":
		return true
	}
	return false
}

func (t *protectedModelTurn) output(maxOutput int) (string, error) {
	if t.finalStatus() != "completed" || t.terminal.Error != nil {
		return "", domain.Unavailable
	}
	var text string
	count := 0
	for _, item := range t.terminal.Items {
		if !routeItemType(item.Type) {
			return "", protocolError
		}
		if item.Type == "agentMessage" {
			text = item.Text
			count++
		}
	}
	if count != 1 || len(text) > maxOutput || strings.TrimSpace(text) == "" {
		return "", errProtectedModelOutput
	}
	return text, nil
}

func interruptProtectedModel(protocol *codexProtocol, turn protectedModelTurn) {
	if turn.thread != "" && turn.id != "" && turn.terminal == nil {
		grace, cancel := context.WithTimeout(context.Background(), protectedModelInterrupt)
		defer cancel()
		protocol.w.ctx = grace
		protocol.id++
		if err := protocol.w.send(map[string]any{
			"id": protocol.id, "method": "turn/interrupt",
			"params": map[string]string{"threadId": turn.thread, "turnId": turn.id},
		}); err == nil {
			for {
				var frame codexFrame
				if err := protocol.w.read(&frame); err != nil || frame.matchesID(protocol.id) {
					break
				}
			}
		}
	}
	protocol.w.killGroup()
}
