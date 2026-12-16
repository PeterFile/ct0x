package provider

import "encoding/json"

type acpPermission struct {
	allow, reject, chosen string
	operation             commandOperation
}

func (p *acpPermission) matchesUpdate(rawName, rawKind, rawInput json.RawMessage) bool {
	var name, kind string
	return (rawName == nil || json.Unmarshal(rawName, &name) == nil && name == "shell") &&
		(rawKind == nil || json.Unmarshal(rawKind, &kind) == nil && kind == "execute") &&
		(rawInput == nil || shellInput(rawInput, true) == p.operation)
}

func (p *acpPermission) options(options []json.RawMessage) bool {
	seen := make(map[string]bool)
	for _, raw := range options {
		var id, name, kind string
		if decodeExactJSONObject(raw, map[string]any{"optionId": &id, "name": &name, "kind": &kind}, false) != nil || !nativeID.MatchString(id) || seen[id] {
			return false
		}
		seen[id] = true
		switch kind {
		case "allow_once":
			if p.allow != "" {
				return false
			}
			p.allow = id
		case "reject_once":
			if p.reject != "" {
				return false
			}
			p.reject = id
		case "allow_always", "reject_always":
		default:
			return false
		}
	}
	return p.allow != "" && p.reject != ""
}

func (a *acpConnection) permissionResult(id json.RawMessage, option string) error {
	outcome := map[string]string{"outcome": "cancelled"}
	if option != "" {
		outcome = map[string]string{"outcome": "selected", "optionId": option}
	}
	return a.w.send(map[string]any{"jsonrpc": acpJSONRPC, "id": id, "result": map[string]any{"outcome": outcome}})
}

func (a *acpConnection) openPermission(frame acpFrame) error {
	q := &a.questions
	id, duplicate, err := q.remember(frame)
	if err != nil || duplicate {
		return err
	}
	var session string
	var tool json.RawMessage
	var options []json.RawMessage
	params := map[string]any{"sessionId": &session, "toolCall": &tool, "options": &options}
	var permission acpPermission
	if decodeExactJSONObject(frame.Params, params, false) != nil || !nativeID.MatchString(session) || session != a.session || !permission.options(options) {
		a.blocked = true
		return a.permissionResult(frame.ID, "")
	}
	if a.cancel == nil || cancelRequested(a.cancel) {
		return a.permissionResult(frame.ID, "")
	}
	reject := func() error {
		a.blocked = true
		return a.permissionResult(frame.ID, permission.reject)
	}
	var name, kind, status, toolID string
	var raw, ignore json.RawMessage
	fields := map[string]any{"toolCallId": &toolID, "name": &name, "status": &status, "kind": &kind, "rawInput": &raw, "title": &ignore, "locations": &ignore}
	if q.open == nil || decodeExactJSONObject(tool, fields, false) != nil || name != "shell" || kind != "execute" || status != "pending" || !nativeID.MatchString(toolID) {
		return reject()
	}
	op := shellInput(raw, true)
	if op.command == "" || q.commands[toolID] != op {
		return reject()
	}
	if err := a.resumeForm(); err != nil {
		return err
	}
	if q.request != nil {
		return reject()
	}
	delete(q.commands, toolID)
	if !a.accepted {
		if err := a.accept(); err != nil {
			return err
		}
		a.accepted = true
	}
	prompt, err := op.prompt(a.w.ctx, q.open, session, "acp-permission:"+toolID, "ACP", q.claim, q.token)
	if err != nil {
		return reject()
	}
	permission.operation = op
	q.request = &acpQuestion{id: frame.ID, requestID: id, tool: toolID, prompt: prompt, permission: &permission}
	return nil
}
