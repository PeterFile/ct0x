package provider

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"agentworkspace/internal/domain"
)

const claudeAskUser = "AskUserQuestion"

type claudeOption struct {
	Label       string `json:"label"`
	Description string `json:"description"`
	Preview     string `json:"preview,omitempty"`
}

func (o *claudeOption) UnmarshalJSON(raw []byte) error {
	return decodeExactJSONObject(raw, map[string]any{"label": &o.Label, "description": &o.Description, "preview": &o.Preview}, false)
}

type claudeAsk struct {
	Question    string         `json:"question"`
	Header      string         `json:"header"`
	MultiSelect bool           `json:"multiSelect"`
	Options     []claudeOption `json:"options"`
}

func (q *claudeAsk) UnmarshalJSON(raw []byte) error {
	return decodeExactJSONObject(raw, map[string]any{"question": &q.Question, "header": &q.Header, "multiSelect": &q.MultiSelect, "options": &q.Options}, false)
}

type claudeAnswered struct {
	Questions   []claudeAsk                  `json:"questions"`
	Answers     map[string]string            `json:"answers"`
	Annotations map[string]map[string]string `json:"annotations,omitempty"`
	Response    string                       `json:"response,omitempty"`
}

type claudeOffer struct {
	message   string
	operation commandOperation
	questions []claudeAsk
}

type claudeQuestions struct {
	blocked  bool
	session  string
	offers   map[string]claudeOffer
	requests map[string][sha256.Size]byte
	pending  *claudePending
}

type claudePending struct {
	requestID, toolID, message string
	question                   domain.NativeQuestion
	prompt                     domain.NativePrompt
	sent                       claudeAnswered
	received                   bool
	input                      json.RawMessage
	decision                   string
}

var claudeRestrictedPrompt = regexp.MustCompile(`(?i)(?:密码|口令|私钥|验证码|(?:授权|允许|批准|approve|grant|allow).{0,24}(?:访问|操作|读写|写入|读取|删除|修改|执行|运行|权限|登录|access|read|write|execute|delete|permission)|\b(?:password|passcode)\b|(?:输入|提供|粘贴|发送|告诉我|enter|paste|provide|send|type|share).{0,32}(?:密钥|凭据|令牌|secret|private key|api[ _-]?key|access token|auth token))`)

func claudeQuestionsInput(raw json.RawMessage) []claudeAsk {
	var items []claudeAsk
	if decodeExactJSONObject(raw, map[string]any{"questions": &items}, false) != nil || len(items) < 1 || len(items) > 4 {
		return nil
	}
	return items
}

func claudeNativeQuestion(items []claudeAsk, session, toolID string) (domain.NativeQuestion, bool) {
	out := domain.NativeQuestion{Key: "claude:" + toolID, NativeSessionID: session, Text: "请确认以下问题"}
	seen := make(map[string]bool)
	for i, item := range items {
		title := strings.TrimSpace(item.Question)
		if title == "" || title != item.Question || seen[title] || len(item.Options) < 2 || len(item.Options) > 4 ||
			claudeRestrictedPrompt.MatchString(title) || claudeRestrictedPrompt.MatchString(item.Header) {
			return out, false
		}
		seen[title] = true
		q := domain.QuestionItem{ID: domain.ID(fmt.Sprintf("q%d", i+1)), Text: title, Kind: domain.QuestionSingle}
		if item.MultiSelect {
			q.Kind = domain.QuestionMultiple
		} else if len(item.Options) == 2 {
			a, b := item.Options[0].Label, item.Options[1].Label
			if a == "是" && b == "否" || strings.EqualFold(a, "yes") && strings.EqualFold(b, "no") {
				q.Kind = domain.QuestionYesNo
			}
		}
		labels := make(map[string]bool)
		for j, option := range item.Options {
			label := strings.TrimSpace(option.Label)
			if label == "" || label != option.Label || labels[label] || claudeRestrictedPrompt.MatchString(label) || claudeRestrictedPrompt.MatchString(option.Description) {
				return out, false
			}
			labels[label] = true
			choice := domain.QuestionOption{ID: domain.ID(fmt.Sprintf("o%d", j+1)), Label: label, Impact: option.Description}
			if strings.HasSuffix(label, "(Recommended)") || strings.HasSuffix(label, "（推荐）") || strings.HasSuffix(label, "(推荐)") {
				choice.RecommendedReason = option.Description
				choice.Impact = ""
			}
			q.Options = append(q.Options, choice)
		}
		out.Items = append(out.Items, q)
	}
	if len(items) == 1 {
		out.Text = items[0].Question
	}
	return out, len(items) > 0
}

func (q *claudeQuestions) close() {
	if p := q.pending; p != nil {
		q.pending = nil
		p.prompt.Close()
	}
}

func (q *claudeQuestions) assistant(c *claudeConnection, frame claudeFrame, raw json.RawMessage) error {
	if !c.accepted || frame.SessionID == "" || frame.SessionID != c.sessionID {
		return nil
	}
	if q.session == "" {
		q.session = frame.SessionID
	}
	if q.session != frame.SessionID || q.pending == nil && !bytes.Contains(frame.Message, []byte(claudeAskUser)) && !bytes.Contains(frame.Message, []byte("Bash")) {
		return nil
	}
	var origin struct {
		Parent string `json:"parent_tool_use_id"`
	}
	var msg struct {
		ID      string
		Content []struct {
			Type, ID, Name, Text string
			Input                json.RawMessage
		}
	}
	if json.Unmarshal(raw, &origin) != nil || origin.Parent != "" || json.Unmarshal(frame.Message, &msg) != nil || msg.ID == "" {
		return nil
	}
	for _, b := range msg.Content {
		if p := q.pending; p != nil && p.received && p.message != msg.ID && (b.Type == "text" && b.Text != "" || b.Type == "tool_use" && b.ID != "") {
			if err := p.prompt.Record(c.w.ctx, domain.NativeResumed); err != nil {
				return err
			}
			q.close()
		}
		if b.Type != "tool_use" || b.Name != claudeAskUser && b.Name != "Bash" || b.ID == "" || len(b.ID) > 512 {
			continue
		}
		if q.offers == nil {
			q.offers = make(map[string]claudeOffer)
		}
		offer := claudeOffer{message: msg.ID}
		if b.Name == "Bash" {
			offer.operation = shellInput(b.Input, false)
		} else {
			offer.questions = claudeQuestionsInput(b.Input)
		}
		if prev, exists := q.offers[b.ID]; exists {
			if prev.message != "" && !reflect.DeepEqual(prev, offer) {
				q.offers[b.ID] = claudeOffer{}
			}
			continue
		}
		q.offers[b.ID] = offer
	}
	return nil
}

const claudeDenial = "请求未获允许。请勿以业务问答替代原生操作确认。"

func claudeRespond(w *wire, id string, answer any) error {
	decision := map[string]any{"behavior": "deny", "message": claudeDenial}
	if answer != nil {
		decision = map[string]any{"behavior": "allow", "updatedInput": answer}
	}
	return w.send(map[string]any{"type": "control_response", "response": map[string]any{"subtype": "success", "request_id": id, "response": decision}})
}

func (q *claudeQuestions) control(c *claudeConnection, req *domain.RunRequest, frame claudeFrame, raw json.RawMessage) error {
	id := frame.RequestID
	if id == "" || len(id) > 512 || id == "init" || id == "interrupt" {
		return protocolError
	}
	if q.requests == nil {
		q.requests = make(map[string][sha256.Size]byte)
	}
	if frame.Type == "control_cancel_request" {
		if frame.SessionID != "" && frame.SessionID != q.session {
			return nil
		}
		q.requests[id] = [sha256.Size]byte{}
		if q.pending != nil && q.pending.requestID == id {
			q.close()
		}
		return nil
	}
	digest := sha256.Sum256(raw)
	if seen, exists := q.requests[id]; exists {
		if seen != digest && q.pending != nil && q.pending.requestID == id {
			return protocolError
		}
		return nil
	}
	q.requests[id] = digest
	deny := func() error {
		if frame.Request.Subtype == "can_use_tool" && frame.Request.Tool != claudeAskUser {
			q.blocked = true
		}
		return claudeRespond(c.w, id, nil)
	}
	if req.OpenQuestion == nil || q.pending != nil || q.session == "" || q.session != c.sessionID ||
		req.NativeSessionID != "" && req.NativeSessionID != q.session || frame.SessionID != "" && frame.SessionID != q.session || cancelRequested(c.cancel) {
		return deny()
	}
	var request, input json.RawMessage
	var kind, tool, toolID, label, parent string
	var interactive bool
	if decodeExactJSONObject(raw, map[string]any{
		"type": &frame.Type, "request_id": &frame.RequestID, "request": &request,
		"session_id": &frame.SessionID, "parent_tool_use_id": &parent,
	}, false) != nil || parent != "" {
		return deny()
	}
	if frame.Request.Tool == "Bash" {
		var ignore json.RawMessage
		if decodeExactJSONObject(request, map[string]any{
			"subtype": &kind, "tool_name": &tool, "tool_use_id": &toolID, "input": &input,
			"display_name": &ignore, "description": &ignore, "permission_suggestions": &ignore, "blocked_path": &ignore,
		}, false) != nil || kind != "can_use_tool" || tool != "Bash" || c.toolNames[toolID] != "Bash" {
			return deny()
		}
		offer := q.offers[toolID]
		q.offers[toolID] = claudeOffer{}
		op := shellInput(input, false)
		if offer.message == "" || op.command == "" || op != offer.operation {
			return deny()
		}
		op.cwd = req.CWD
		prompt, err := op.prompt(c.w.ctx, req.OpenQuestion, q.session, "claude-permission:"+toolID, "Claude Code", req.ClaimToken, req.MCPToken)
		if err != nil {
			return deny()
		}
		q.pending = &claudePending{requestID: id, toolID: toolID, message: offer.message, input: input, prompt: prompt}
		return nil
	}
	if decodeExactJSONObject(request, map[string]any{
		"subtype": &kind, "tool_name": &tool, "tool_use_id": &toolID,
		"requires_user_interaction": &interactive, "display_name": &label, "input": &input,
	}, false) != nil ||
		!interactive || kind != "can_use_tool" || tool != claudeAskUser || c.toolNames[toolID] != claudeAskUser {
		return deny()
	}
	offer := q.offers[toolID]
	if offer.message == "" {
		return deny()
	}
	q.offers[toolID] = claudeOffer{}
	if len(offer.questions) == 0 || !reflect.DeepEqual(offer.questions, claudeQuestionsInput(input)) {
		return deny()
	}
	question, ok := claudeNativeQuestion(offer.questions, q.session, toolID)
	if !ok {
		return deny()
	}
	visible, _ := json.Marshal(question.Items)
	if req.MCPToken != "" && bytes.Contains(visible, []byte(req.MCPToken)) ||
		req.ClaimToken != "" && bytes.Contains(visible, []byte(req.ClaimToken)) {
		return deny()
	}
	prompt, err := req.OpenQuestion(c.w.ctx, question)
	if err != nil {
		return deny()
	}
	q.pending = &claudePending{
		requestID: id, toolID: toolID, message: offer.message, question: question,
		prompt: prompt, sent: claudeAnswered{Questions: offer.questions},
	}
	return nil
}

func (p *claudePending) answer(in domain.NativeAnswer) error {
	p.sent.Answers = make(map[string]string)
	if len(in.Answers) == 0 {
		if strings.TrimSpace(in.Text) == "" {
			return protocolError
		}
		p.sent.Response = in.Text
		return nil
	}
	if len(in.Answers) != len(p.question.Items) {
		return protocolError
	}
	for i, question := range p.question.Items {
		answer := in.Answers[i]
		if answer.QuestionID != question.ID || question.Kind != domain.QuestionMultiple && len(answer.OptionIDs) > 1 {
			return protocolError
		}
		var selected []string
		for _, opt := range question.Options {
			if slices.Contains(answer.OptionIDs, opt.ID) {
				selected = append(selected, opt.Label)
			}
		}
		if len(selected) != len(answer.OptionIDs) || len(selected) == 0 && strings.TrimSpace(answer.Text) == "" {
			return protocolError
		}
		if len(selected) == 0 {
			p.sent.Answers[question.Text] = answer.Text
			continue
		}
		p.sent.Answers[question.Text] = strings.Join(selected, ", ")
		if answer.Text != "" {
			if p.sent.Annotations == nil {
				p.sent.Annotations = make(map[string]map[string]string)
			}
			p.sent.Annotations[question.Text] = map[string]string{"notes": answer.Text}
		}
	}
	return nil
}

func (q *claudeQuestions) next(c *claudeConnection, cancel <-chan struct{}) (json.RawMessage, error) {
	w := c.w
	p := q.pending
	if p == nil {
		return w.next(cancel)
	}
	tool := claudeAskUser
	if p.input != nil {
		tool = "Bash"
	}
	if c.sessionID != q.session || c.toolNames[p.toolID] != tool {
		return nil, protocolError
	}
	if p.prompt.Ready == nil {
		return w.next(cancel)
	}
	select {
	case <-w.ctx.Done():
		return nil, w.ctx.Err()
	case <-cancel:
		return nil, errAdapterCancelRequested
	case raw, ok := <-w.incoming:
		if !ok {
			return nil, io.EOF
		}
		return raw, nil
	case <-p.prompt.Ready:
		select {
		case raw, ok := <-w.incoming:
			if !ok {
				return nil, io.EOF
			}
			return raw, nil
		default:
		}
	}
	if cancelRequested(cancel) {
		return nil, errAdapterCancelRequested
	}
	if w.ctx.Err() != nil {
		return nil, w.ctx.Err()
	}
	if p.sent.Answers == nil && p.decision == "" {
		in, err := p.prompt.Claim(w.ctx)
		if err != nil {
			if p.input != nil {
				q.blocked = true
			}
			q.close()
			if err := claudeRespond(w, p.requestID, nil); err != nil {
				return nil, err
			}
			return w.next(cancel)
		}
		if p.input != nil {
			p.decision = "deny"
			if allowOnce(in) {
				p.decision = "allow"
			} else if in.Permission != domain.DenyOnce {
				p.decision = "blocked"
				q.blocked = true
			}
		} else if err := p.answer(in); err != nil {
			return nil, err
		}
	}
	if cancelRequested(cancel) {
		return nil, errAdapterCancelRequested
	}
	select {
	case raw, ok := <-w.incoming:
		if !ok {
			return nil, io.EOF
		}
		return raw, nil
	default:
	}
	var response any = &p.sent
	if p.input != nil {
		if p.decision == "allow" {
			response = p.input
		} else {
			response = nil
		}
	}
	if err := claudeRespond(w, p.requestID, response); err != nil {
		return nil, err
	}
	p.prompt.Ready = nil
	return w.next(cancel)
}

func (q *claudeQuestions) receipt(ctx context.Context, frame claudeFrame, raw json.RawMessage) error {
	p := q.pending
	if len(q.offers) == 0 || frame.SessionID != q.session {
		return nil
	}
	var msg struct {
		Parent  string          `json:"parent_tool_use_id"`
		Result  json.RawMessage `json:"tool_use_result"`
		Message struct {
			Content []struct {
				Type    string
				ToolID  string          `json:"tool_use_id"`
				IsError bool            `json:"is_error"`
				Content json.RawMessage `json:"content"`
			}
		}
	}
	if json.Unmarshal(raw, &msg) != nil || msg.Parent != "" {
		return nil
	}
	for _, block := range msg.Message.Content {
		if block.Type != "tool_result" {
			continue
		}
		if _, ok := q.offers[block.ToolID]; ok {
			q.offers[block.ToolID] = claudeOffer{}
		}
		if p == nil || p.received || block.ToolID != p.toolID {
			continue
		}
		matched := !block.IsError
		switch p.decision {
		case "deny":
			var content string
			matched = block.IsError && json.Unmarshal(block.Content, &content) == nil && strings.Contains(content, claudeDenial)
		case "blocked":
			matched = false
		case "":
			var result claudeAnswered
			matched = matched && json.Unmarshal(msg.Result, &result) == nil && reflect.DeepEqual(result, p.sent)
		}
		if p.prompt.Ready != nil || !matched {
			q.close()
			return nil
		}
		if err := p.prompt.Record(ctx, domain.NativeReceived); err != nil {
			return err
		}
		p.received = true
		break
	}
	return nil
}
