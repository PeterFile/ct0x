package httpapi

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strconv"
	"strings"
	"unicode/utf8"

	"agentworkspace/internal/domain"
)

type toolDefinition struct {
	Name        domain.ToolName `json:"name"`
	Description string          `json:"description"`
	Schema      toolSchema      `json:"inputSchema"`
	decode      func(json.RawMessage) (any, bool)
}

type toolSchema struct {
	validate             func(string) bool
	Type                 string                 `json:"type"`
	Description          string                 `json:"description,omitempty"`
	Properties           *map[string]toolSchema `json:"properties,omitempty"`
	AdditionalProperties *bool                  `json:"additionalProperties,omitempty"`
	Required             []string               `json:"required,omitempty"`
	Items                *toolSchema            `json:"items,omitempty"`
	Enum                 []string               `json:"enum,omitempty"`
	Minimum              int                    `json:"minimum,omitempty"`
	Maximum              int                    `json:"maximum,omitempty"`
}

func makeTool[T any](name domain.ToolName, description string) toolDefinition {
	schema := schemaFor(reflect.TypeFor[T]())
	return toolDefinition{name, description, schema, func(raw json.RawMessage) (any, bool) {
		var input T
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.UseNumber()
		if !utf8.Valid(raw) || !schema.accepts(decoder) || json.Unmarshal(raw, &input) != nil {
			return nil, false
		}
		return input, true
	}}
}

func schemaFor(t reflect.Type) toolSchema {
	switch t.Kind() {
	case reflect.Pointer:
		return schemaFor(t.Elem())
	case reflect.Struct:
		fields := make(map[string]toolSchema)
		no := false
		schema := toolSchema{Type: "object", Properties: &fields, AdditionalProperties: &no}
		for _, field := range reflect.VisibleFields(t) {
			if field.Anonymous {
				continue
			}
			name, options, _ := strings.Cut(field.Tag.Get("json"), ",")
			if name == "-" {
				continue
			}
			child := schemaFor(field.Type)
			describeToolField(t, name, &child)
			switch name {
			case "around":
				child.Maximum = 10
			case "limit":
				child.Minimum, child.Maximum = 1, 200
			case "before", "after":
				child.validate = func(value string) bool { return bounded(value, 2048) }
			case "length":
				child.Minimum, child.Maximum = 1, domain.MaxWorkspaceReadChunkBytes
			case "idempotency_key":
				child.validate = validKey
			}
			fields[name] = child
			if options != "omitempty" {
				schema.Required = append(schema.Required, name)
			}
		}
		return schema
	case reflect.Slice:
		child := schemaFor(t.Elem())
		return toolSchema{Type: "array", Items: &child}
	case reflect.Int, reflect.Int64:
		return toolSchema{Type: "integer"}
	case reflect.Bool:
		return toolSchema{Type: "boolean"}
	default:
		return toolSchema{Type: "string"}
	}
}

func describeToolField(parent reflect.Type, name string, field *toolSchema) {
	switch parent {
	case reflect.TypeFor[domain.ToolChannelTodoInput]():
		if name == "action" {
			field.Enum = []string{"list", "add", "update"}
			field.Description = "Use list to browse pages, add with title, or update with todo_id. Writes require idempotency_key."
		}
	case reflect.TypeFor[domain.ToolCoordinateTaskInput]():
		switch name {
		case "action":
			field.Enum = []string{"append", "pause", "resume"}
			field.Description = "Use append to add a requirement. Reopen a completed task only on explicit request. Use pause to request a pause and resume when the user asks to continue. In a subarea, only append is available."
		case "source_message_id":
			field.Description = "Both append and resume require the ID of the user's original message from this turn."
		case "correction":
			field.Description = "Optional course correction for pause only."
		}
	case reflect.TypeFor[domain.ToolReadHistoryInput]():
		switch name {
		case "kind":
			field.Enum = []string{"message", "task", "report", "execution", "experience"}
			field.Description = "Filter by source type. Omit to search all types with query."
		case "around":
			field.Description = "For a message or execution record, include 1 to 10 entries on each side in the same conversation or run."
		}
	case reflect.TypeFor[domain.ToolProposeDecisionInput]():
		switch name {
		case "items":
			field.Description = "Up to 12 questions, each with its own options. Omit top-level options and recommended when using items."
		case "options":
			field.Description = "Choices for a single question without items."
		case "recommended":
			field.Description = "Zero-based index of the recommended choice in the top-level options."
		}
	case reflect.TypeFor[domain.QuestionItem]():
		if name == "kind" {
			field.Enum = []string{string(domain.QuestionYesNo), string(domain.QuestionSingle), string(domain.QuestionMultiple)}
			field.Description = "Use exactly two choices for yes_no and 2 to 20 choices for single or multiple selection."
		}
	}
}

func (s toolSchema) accepts(decoder *json.Decoder) bool {
	token, err := decoder.Token()
	if err != nil {
		return false
	}
	switch s.Type {
	case "object":
		if token != json.Delim('{') {
			return false
		}
		seen := make(map[string]bool)
		for decoder.More() {
			key, err := decoder.Token()
			name, ok := key.(string)
			if err != nil || !ok || seen[name] {
				return false
			}
			child, ok := (*s.Properties)[name]
			if !ok || !child.accepts(decoder) {
				return false
			}
			seen[name] = true
		}
		for _, name := range s.Required {
			if !seen[name] {
				return false
			}
		}
		_, err = decoder.Token()
		return err == nil
	case "array":
		if token != json.Delim('[') {
			return false
		}
		for decoder.More() {
			if !s.Items.accepts(decoder) {
				return false
			}
		}
		_, err = decoder.Token()
		return err == nil
	case "integer":
		number, ok := token.(json.Number)
		if !ok {
			return false
		}
		n, err := strconv.ParseInt(string(number), 10, 64)
		return err == nil && n >= int64(s.Minimum) && (s.Maximum == 0 || n <= int64(s.Maximum))
	case "boolean":
		_, ok := token.(bool)
		return ok
	case "string":
		text, ok := token.(string)
		return ok && (s.validate == nil || s.validate(text))
	default:
		return false
	}
}

var memberTools = [...]toolDefinition{
	makeTool[domain.ToolChannelTodoInput](domain.ToolChannelTodos, "Manage shared channel to-dos without starting work. Link a task via task_id to follow its status. Set done only for unlinked to-dos."),
	makeTool[domain.ToolPage](domain.ToolListMembers, "列出当前频道成员"),
	makeTool[domain.ToolCreateMemberInput](domain.ToolCreateMember, "管理员按职责组队。可指定已有 invite_member_id 或获准 profile_id，为已准入工作提供 task_id。多条聊天请求时传本轮 source_message_id。增员不派工，任务负责人用 delegate_work 分工"),
	makeTool[domain.ToolSendMessageInput](domain.ToolSendMessage, `Include idempotency_key. In discussions, send one reply with as_reply=true and all selected peers in recipient_member_ids. Put only your view and specific questions in content, never a handoff or status report. Check list_members only if needed. In public discussions, this reply is the invitation. Stop on success even with partial delivery. In private discussions, invite exactly the other selected members if the user chose several. Return private opinions only to the initiator. Stop on success without publishing the exchange. In ordinary chat, as_reply=true ends your turn only after full delivery with no additional input. Only the main channel's default responder may silently forward the original question before speaking. This turn must contain one user message with no explicit recipients. The user must want one named teammate alone to answer. Set forward_question=true, content="", and exactly one ID in recipient_member_ids. Never combine forward_question=true with as_reply=true. Stop silently on delivery.`),
	makeTool[domain.ToolReadAttachmentInput](domain.ToolReadAttachment, "Read attachments from messages delivered to you or from this task's source messages. Get attachment_id from /attachments/{attachment_id}/content. Decode each page's content using encoding. Pass next_offset as offset to continue."),
	makeTool[domain.ToolReadHistoryInput](domain.ToolReadHistory, "Search this channel and its subareas with query. To read a record, provide either source_id or message_id and omit query and before. For long records, use source_id and pass next_offset as offset."),
	makeTool[domain.ToolExplanationInput](domain.ToolPublishRunExplanation, "发布本轮的运行说明"),
	makeTool[domain.ToolCreateTaskInput](domain.ToolCreateTask, "主频道默认接话人根据本轮收到的用户原话创建子区。无需补写要求。聊天中有明确补充时，requirement_quote 必须逐字引用，引用本频道中更早的用户原话时附 requirement_message_id。指定负责人时填写 assignee_member_id。已有进展写入 handoff，handoff_files 只填项目原目录下相关文件的相对路径。"),
	makeTool[domain.ToolCoordinateTaskInput](domain.ToolCoordinateTask, "Change a task in this channel at the user's request. Discussions, status checks and references alone require no action. Report pause_state without polling. A pause is pending when requested and in effect when paused."),
	makeTool[domain.ToolConfirmWorkInputArgs](domain.ToolConfirmWorkInput, "Confirm an item from work_inputs only after completing it. Set work_input_id to the item's id. Receiving or reading it is insufficient. Unconfirmed items block task completion."),
	makeTool[domain.ToolReadTaskProgressInput](domain.ToolReadTaskProgress, "Check progress by task_id in this channel. By default, get the latest accessible report for this revision and its source, if available. Pass report_id to select a specific report."),
	makeTool[domain.ToolProposeDecisionInput](domain.ToolProposeTaskDecision, "Ask once when the user needs to decide. Use this tool for multiple questions or multi-select, or a native prompt for one simple question if available. Set question to the main prompt. Include task_id for task work. In items, give each question and its options stable IDs. Describe each option's impact. Use recommended_reason to explain a recommendation. End the turn on success. The platform returns the answer. Answers grant no permissions."),
	makeTool[domain.ToolDelegateInput](domain.ToolDelegateWork, "Delegate a focused question to a teammate in this channel. Include the necessary context in question because the teammate does not share your working directory."),
	makeTool[domain.ToolHandbackInput](domain.ToolHandbackWork, "Provide task_id and put your conclusion and evidence in report. Delegates must include the current delegation_id. Task owners omit it when reporting to the channel administrator."),
	makeTool[domain.ToolSearchSkillsInput](domain.ToolSearchSkills, "Search available skills."),
	makeTool[domain.ToolLoadSkillInput](domain.ToolLoadSkill, "Load a skill or one of its resources by snapshot_id."),
	makeTool[domain.ToolCreateSkillDraftInput](domain.ToolCreateSkillDraft, "Save a project skill draft as SKILL.md in this channel."),
}
