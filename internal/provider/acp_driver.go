package provider

import (
	"encoding/json"
	"strings"

	"agentworkspace/internal/domain"
)

type ACPSpec struct {
	CompactMethod           string
	agentName, agentVersion string
	selectModel             func(json.RawMessage) (string, error)
}

type acpDriver struct {
	compactionAttempted bool
	spec                ACPSpec
	w                   *wire
	cancel              <-chan struct{}
	activity            *activitySink
	receipt             *domain.ExecutionReceipt
	event               func(domain.ProviderEvent) error
	claim, token        string
	session             string
	id                  int
	model, generation   string
	contextWindow       *domain.ContextWindowObservation
	promptUsage         json.RawMessage
	text                strings.Builder
	questions           acpQuestions
	blocked             bool
}

func newACPDriver(spec ACPSpec, w *wire, cancel <-chan struct{}, req domain.RunRequest, activity *activitySink, receipt *domain.ExecutionReceipt, event func(domain.ProviderEvent) error) *acpDriver {
	return &acpDriver{
		spec: spec, w: w, cancel: cancel, activity: activity, receipt: receipt, event: event,
		claim: req.ClaimToken, token: req.MCPToken, generation: req.ContextGeneration,
		questions: acpQuestions{open: req.OpenQuestion},
	}
}

func (a *acpDriver) containsSecret(value string) bool {
	return a.claim != "" && strings.Contains(value, a.claim) || a.token != "" && strings.Contains(value, a.token)
}

func (a *acpDriver) run(req domain.RunRequest, mcp *acpMCPServer) (adapterResult, error) {
	if req.NativeSessionID != "" && (!nativeID.MatchString(req.NativeSessionID) || a.containsSecret(req.NativeSessionID)) ||
		req.Prompt == "" && (a.spec.CompactMethod == "" || req.NativeSessionID == "") {
		return adapterResult{state: domain.RunNotStarted}, domain.Invalid
	}
	defer a.questions.close()
	if req.Prompt != "" {
		a.receipt.WriteEvidence = domain.WriteInputNotSent
	}
	init, err := a.initialize(a.spec.agentName != "")
	if err != nil {
		return acpSetupError(err)
	}
	if init.protocolVersion == 0 {
		return adapterResult{}, protocolError
	}
	if init.protocolVersion != acpVersion {
		return adapterResult{state: domain.RunNotStarted, reason: "ACP 协议版本不兼容"}, domain.Unavailable
	}
	if a.spec.agentName != "" && (init.name != a.spec.agentName || a.spec.agentVersion == "" || init.version != a.spec.agentVersion) {
		return acpConfigError("身份或版本与登记的 " + a.spec.agentName + " 不一致")
	}
	method := "session/new"
	if req.NativeSessionID != "" {
		method = init.resumeMethod()
		if method == "" {
			return acpConfigError("未声明会话续接能力")
		}
	}
	setup := struct {
		SessionID  string         `json:"sessionId,omitempty"`
		CWD        string         `json:"cwd"`
		MCPServers []acpMCPServer `json:"mcpServers"`
	}{SessionID: req.NativeSessionID, CWD: req.CWD, MCPServers: []acpMCPServer{}}
	if mcp != nil {
		if !init.httpMCP {
			return adapterResult{state: domain.RunNotStarted, reason: "ACP 提供方未声明 HTTP MCP 能力"}, domain.Unavailable
		}
		setup.MCPServers = append(setup.MCPServers, *mcp)
	}
	var session json.RawMessage
	if err := a.call(method, setup, &session); err != nil {
		return acpSetupError(err)
	}
	a.session, err = acpSessionID(session, req.NativeSessionID)
	if err != nil || a.session == "" || a.containsSecret(a.session) {
		return adapterResult{}, protocolError
	}
	if req.NativeSessionID != "" && a.session != req.NativeSessionID {
		return acpConfigError("返回了不匹配的会话标识")
	}
	if a.spec.selectModel != nil {
		a.model, err = a.spec.selectModel(session)
		if err != nil {
			return acpConfigError(err.Error())
		}
	} else if req.Prompt != "" && (req.Model != "" || req.ThinkingLevel != "") {
		if result, err := a.configure(req, session); result.state != "" || err != nil {
			return result, err
		}
	} else if a.generation != "" {
		a.observeModelConfig(session)
	}
	if req.Prompt == "" {
		return a.compact()
	}
	a.receipt.WriteEvidence = ""
	return a.prompt(req)
}

func (a *acpDriver) compact() (adapterResult, error) {
	var id, status string
	params := map[string]string{"sessionId": a.session}
	err := a.call(a.spec.CompactMethod, params, acpFields{"sessionId": &id, "status": &status})
	if err == nil && (id != a.session || status != "completed") {
		err = protocolError
	}
	if err != nil {
		return adapterResult{state: domain.RunUnknown, reason: "ACP 会话压缩未获确认，需对账"}, err
	}
	return adapterResult{state: domain.RunSucceeded}, nil
}

func (a *acpDriver) accept() error {
	if a.receipt.AcceptedAt != nil {
		return nil
	}
	a.receipt.NativeSessionID = a.session
	return acknowledge(a.receipt, a.event)
}

func (a *acpDriver) complete(result adapterResult) error {
	r := a.receipt
	if result.accepted {
		if err := a.accept(); err != nil {
			return err
		}
	} else if result.state == domain.RunSucceeded {
		r.NativeSessionID = a.session
	}
	r.State, r.Reason = result.state, result.reason
	r.Text = redactDriverText(a.text.String(), a.token)
	a.recordPromptUsage(r)
	if window := a.contextWindow; r.State == domain.RunSucceeded && window != nil &&
		window.NativeSessionID == r.NativeSessionID && !a.containsSecret(window.Model) {
		r.ContextWindow = window
	}
	return nil
}
