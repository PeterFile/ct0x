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
			if field.Type == reflect.TypeFor[domain.QuestionKind]() {
				child.Enum = []string{string(domain.QuestionYesNo), string(domain.QuestionSingle), string(domain.QuestionMultiple)}
			}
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
	makeTool[domain.ToolChannelTodoInput](domain.ToolChannelTodos, "频道共有待办。action=list 分页查看，add 传 title 只记录不开工，update 传 todo_id。写入需 idempotency_key。可用 task_id 关联本频道子区并自动跟随状态，未关联时可传 done。"),
	makeTool[domain.ToolPage](domain.ToolListMembers, "列出当前频道成员"),
	makeTool[domain.ToolCreateMemberInput](domain.ToolCreateMember, "管理员按职责组队。可指定已有 invite_member_id 或获准 profile_id，为已准入工作提供 task_id。多条聊天请求时传本轮 source_message_id。增员不派工，任务负责人用 delegate_work 分工"),
	makeTool[domain.ToolSendMessageInput](domain.ToolSendMessage, `Include idempotency_key. In discussions, send one reply with as_reply=true and all selected peers in recipient_member_ids. Put only your view and specific questions in content, never a handoff or status report. Check list_members only if needed. In public discussions, this reply is the invitation. Stop on success even with partial delivery. In private discussions, invite exactly the other selected members if the user chose several. Return private opinions only to the initiator. Stop on success without publishing the exchange. In ordinary chat, as_reply=true ends your turn only after full delivery with no additional input. Only the main channel's default responder may silently forward the original question before speaking. This turn must contain one user message with no explicit recipients. The user must want one named teammate alone to answer. Set forward_question=true, content="", and exactly one ID in recipient_member_ids. Never combine forward_question=true with as_reply=true. Stop silently on delivery.`),
	makeTool[domain.ToolReadAttachmentInput](domain.ToolReadAttachment, "读取已投递给你的聊天消息或本任务来源消息中的附件。从附件链接 /attachments/{attachment_id}/content 取得标识。若有 next_offset，传为 offset 继续读取。按 encoding 解码每页 content。"),
	makeTool[domain.ToolReadHistoryInput](domain.ToolReadHistory, "查本频道及全部子区。query 全文搜索，kind 可选 message、task、report、execution、experience。回读用 source_id 或 message_id，不带 query 和 before。around 取同一对话或执行前后各 1 至 10 条。长文用 source_id 续读，将 next_offset 传给 offset。"),
	makeTool[domain.ToolExplanationInput](domain.ToolPublishRunExplanation, "发布本轮的运行说明"),
	makeTool[domain.ToolCreateTaskInput](domain.ToolCreateTask, "主频道默认接话人根据本轮收到的用户原话创建子区。无需补写要求。聊天中有明确补充时，requirement_quote 必须逐字引用，引用本频道中更早的用户原话时附 requirement_message_id。指定负责人时填写 assignee_member_id。已有进展写入 handoff，handoff_files 只填项目原目录下相关文件的相对路径。"),
	makeTool[domain.ToolCoordinateTaskInput](domain.ToolCoordinateTask, "对本频道任务操作。append 将本轮 source_message_id 对应的用户原话追加给负责人，仅明确要求续改才重开已完成任务。pause 请求暂停，可用 correction 留下纠偏说明。resume 在用户明确要求后恢复。查询、讨论和引用不使用本工具。"),
	makeTool[domain.ToolConfirmWorkInputArgs](domain.ToolConfirmWorkInput, "Confirm an item from work_inputs only after completing it. Set work_input_id to the item's id. Receiving or reading it is insufficient. Unconfirmed items block task completion."),
	makeTool[domain.ToolReadTaskProgressInput](domain.ToolReadTaskProgress, "按 task_id 查询当前频道的任务进展。默认附上当前修订中最近一条可读的工作报告和来源，可用 report_id 指定报告。"),
	makeTool[domain.ToolProposeDecisionInput](domain.ToolProposeTaskDecision, "仅在需要用户取舍时提问。question 写总问题，items 可合并多题，题目和选项各有稳定 id。yes_no 给两项，single 单选，multiple 多选。用 impact 说明影响，推荐项填写 recommended_reason。工作中传当前 task_id，成功后结束本轮，答复会送回。普通选择不授予权限。"),
	makeTool[domain.ToolDelegateInput](domain.ToolDelegateWork, "Delegate a focused question to a teammate in this channel. Include the necessary context in question because the teammate does not share your working directory."),
	makeTool[domain.ToolHandbackInput](domain.ToolHandbackWork, "Provide task_id and put your conclusion and evidence in report. Delegates must include the current delegation_id. Task owners omit it when reporting to the channel administrator."),
	makeTool[domain.ToolSearchSkillsInput](domain.ToolSearchSkills, "检索可用技能"),
	makeTool[domain.ToolLoadSkillInput](domain.ToolLoadSkill, "加载指定技能或资源"),
	makeTool[domain.ToolCreateSkillDraftInput](domain.ToolCreateSkillDraft, "在当前频道保存 SKILL.md 项目技能草稿"),
}
