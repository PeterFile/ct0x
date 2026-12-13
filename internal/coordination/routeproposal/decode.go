package routeproposal

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"agentworkspace/internal/domain"
)

func (r Request) Decode(output io.Reader) (Proposal, error) {
	if r.prompt == "" || output == nil {
		return Proposal{}, ErrInvalidProposal
	}
	raw, err := io.ReadAll(io.LimitReader(output, MaxProposalBytes+1))
	if err != nil || len(raw) > MaxProposalBytes || !utf8.Valid(raw) {
		return Proposal{}, ErrInvalidProposal
	}
	p, err := r.decode(raw)
	if err != nil {
		return Proposal{}, fmt.Errorf("%w，%s", ErrInvalidProposal, err)
	}
	return p, nil
}

func (r Request) decode(raw []byte) (Proposal, error) {
	fields, err := exactObject(raw, "action", "task_ref", "goal_summary", "speaker_ref", "reason", "workspace_need", "clarification",
		"workspace_target", "directory_limit", "objective_ref", "supplemental_requirement")
	if err != nil {
		return Proposal{}, err
	}
	var p Proposal
	intent, err := jsonText(fields["action"], 32)
	if err != nil {
		return p, err
	}
	p.Intent = Intent(intent)
	switch p.Intent {
	case Discuss, NewWork, ContinueTask, Clarify:
	default:
		return p, errors.New("意图超出枚举范围")
	}
	p.GoalSummary, err = jsonText(fields["goal_summary"], maxGoalRunes)
	if err != nil || strings.TrimSpace(p.GoalSummary) == "" {
		return p, errors.New("目标摘要须为非空且有界的文本")
	}
	if p.Intent == Clarify {
		p.Clarification, err = jsonText(fields["clarification"], maxClarifyRunes)
		if err != nil || strings.TrimSpace(p.Clarification) == "" {
			return p, errors.New("澄清意图需要一个具体问题")
		}
	} else if !jsonNull(fields["clarification"]) {
		return p, errors.New("只有澄清意图能附带澄清问题")
	}
	p.Reason, err = jsonText(fields["reason"], maxGoalRunes)
	if err != nil || strings.TrimSpace(p.Reason) == "" {
		return p, errors.New("路由理由须是非空且有界的文本")
	}
	if !jsonNull(fields["task_ref"]) {
		ref, refErr := jsonText(fields["task_ref"], 32)
		p.TaskID = r.tasks[ref]
		if refErr != nil || p.TaskID == "" {
			return p, errors.New("任务引用不在本次可见候选中")
		}
	}
	if p.Intent == ContinueTask && p.TaskID == "" {
		return p, errors.New("续办须匹配本次可见任务")
	}
	if !jsonNull(fields["speaker_ref"]) {
		ref, refErr := jsonText(fields["speaker_ref"], 32)
		candidate, known := r.speakers[ref]
		if refErr != nil || !known {
			return p, errors.New("接话成员引用不在本次候选中")
		}
		p.Speakers = []Speaker{candidate}
	}
	p.Workspace, err = r.decodeWorkspace(fields, p.Intent)
	if err != nil {
		return p, err
	}
	p.ObjectiveMessageID, err = r.decodeObjective(fields["objective_ref"], p.Intent)
	if err != nil {
		return p, err
	}
	p.Requirement, err = r.decodeRequirement(fields["supplemental_requirement"], p.Intent)
	return p, err
}

func (r Request) decodeWorkspace(fields map[string]json.RawMessage, intent Intent) (Workspace, error) {
	rawTarget, err := exactObject(fields["workspace_target"], "kind", "root_ref")
	if err != nil {
		return Workspace{}, err
	}
	need, err := jsonText(fields["workspace_need"], 16)
	if err != nil {
		return Workspace{}, err
	}
	target, err := jsonText(rawTarget["kind"], 24)
	if err != nil {
		return Workspace{}, err
	}
	limit, err := jsonText(fields["directory_limit"], 16)
	if err != nil {
		return Workspace{}, err
	}
	p := Workspace{Need: WorkspaceNeed(need), Target: TargetKind(target), Limit: DirectoryLimit(limit)}
	switch p.Need {
	case NoWorkspaceNeed, WorkspaceRead, WorkspaceWrite, UnclearNeed:
	default:
		return p, errors.New("工作区需求超出枚举范围")
	}
	ref := rawTarget["root_ref"]
	switch p.Target {
	case CandidateRoot:
		if p.RootID, err = rootReference(r.roots, ref); err != nil {
			return p, err
		}
	case NoTarget, CurrentProjectRoot, OutsideRoot, UnclearRoot:
		if !jsonNull(ref) {
			return p, errors.New("只有候选目录能携带目录引用")
		}
	default:
		return p, errors.New("工作区目标超出枚举范围")
	}
	switch p.Limit {
	case Unchanged, ReadOnly, NoAccess:
	default:
		return p, errors.New("目录限制超出枚举范围")
	}
	if (p.Need == NoWorkspaceNeed) != (p.Target == NoTarget) {
		return p, errors.New("工作区需求与目录目标冲突")
	}
	if (p.Need == UnclearNeed || p.Target == UnclearRoot) && intent != Clarify {
		return p, errors.New("工作区需求或目标不明，需要先澄清")
	}
	if (p.Limit == NoAccess && p.Need != NoWorkspaceNeed) || (p.Limit == ReadOnly && p.Need == WorkspaceWrite) {
		return p, errors.New("工作区需求超出当前提案给出的目录限制")
	}
	return p, nil
}

func rootReference(roots map[string]domain.ID, raw []byte) (domain.ID, error) {
	ref, err := jsonText(raw, 24)
	id := roots[ref]
	if err != nil || id == "" {
		return "", errors.New("目录引用不在本次可见候选中")
	}
	return id, nil
}

func exactObject(raw []byte, keys ...string) (map[string]json.RawMessage, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if first, err := dec.Token(); err != nil || first != json.Delim('{') {
		return nil, errors.New("预期 JSON 对象")
	}
	fields := make(map[string]json.RawMessage, len(keys))
	for dec.More() {
		key, err := dec.Token()
		name, ok := key.(string)
		if err != nil || !ok || !slices.Contains(keys, name) {
			return nil, errors.New("提案包含未定义字段")
		}
		if _, seen := fields[name]; seen {
			return nil, errors.New("提案包含重复字段")
		}
		var value json.RawMessage
		if dec.Decode(&value) != nil {
			return nil, errors.New("提案字段不是有效 JSON")
		}
		fields[name] = value
	}
	if last, err := dec.Token(); err != nil || last != json.Delim('}') {
		return nil, errors.New("JSON 对象未正确结束")
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("JSON 对象后有额外内容")
	}
	if len(fields) != len(keys) {
		return nil, errors.New("提案缺少必填字段")
	}
	return fields, nil
}

func jsonText(raw []byte, maxRunes int) (string, error) {
	var value string
	if len(raw) == 0 || raw[0] != '"' || json.Unmarshal(raw, &value) != nil ||
		(strings.ContainsRune(value, utf8.RuneError) && !pairedSurrogates(raw)) {
		return "", errors.New("预期有效的 JSON 字符串")
	}
	if utf8.RuneCountInString(value) > maxRunes {
		return "", errors.New("提案字符串超出上限")
	}
	return value, nil
}

func jsonNull(raw []byte) bool {
	return bytes.Equal(raw, []byte("null"))
}

func pairedSurrogates(raw []byte) bool {
	for pos := 0; pos < len(raw)-1; pos++ {
		if raw[pos] != '\\' {
			continue
		}
		pos++
		if raw[pos] != 'u' {
			continue
		}
		code, _ := strconv.ParseUint(string(raw[pos+1:pos+5]), 16, 16)
		pos += 4
		if code >= 0xDC00 && code <= 0xDFFF {
			return false
		}
		if code < 0xD800 || code > 0xDBFF {
			continue
		}
		if pos+6 >= len(raw) || raw[pos+1] != '\\' || raw[pos+2] != 'u' {
			return false
		}
		next, _ := strconv.ParseUint(string(raw[pos+3:pos+7]), 16, 16)
		if next < 0xDC00 || next > 0xDFFF {
			return false
		}
		pos += 6
	}
	return true
}
