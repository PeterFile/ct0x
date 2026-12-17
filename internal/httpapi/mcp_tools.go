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
			field.Description = "list 分页查看。add 传 title，update 传 todo_id，写入需 idempotency_key。"
		}
	case reflect.TypeFor[domain.ToolCoordinateTaskInput]():
		switch name {
		case "action":
			field.Enum = []string{"append", "pause", "resume"}
			field.Description = "append 追加要求，用户明确要求续改时可重开已完成的任务。pause 请求暂停，resume 按用户要求恢复。子区内仅用 append。"
		case "source_message_id":
			field.Description = "append 和 resume 需提供本轮用户原话的编号。"
		case "correction":
			field.Description = "仅 pause 可附纠偏说明。"
		}
	case reflect.TypeFor[domain.ToolReadHistoryInput]():
		switch name {
		case "kind":
			field.Enum = []string{"message", "task", "report", "execution", "experience"}
			field.Description = "限定检索来源。全文检索时省略可查全部类型。"
		case "around":
			field.Description = "回读消息或执行记录时，取同一对话或执行前后各 1 至 10 条。"
		}
	case reflect.TypeFor[domain.ToolProposeDecisionInput]():
		switch name {
		case "items":
			field.Description = "最多 12 题，每题自带 options。与顶层 options 和 recommended 互斥。"
		case "options":
			field.Description = "单题简写的选项，仅在省略 items 时使用。"
		case "recommended":
			field.Description = "顶层 options 中推荐项的索引，从 0 开始。"
		}
	case reflect.TypeFor[domain.QuestionItem]():
		if name == "kind" {
			field.Enum = []string{string(domain.QuestionYesNo), string(domain.QuestionSingle), string(domain.QuestionMultiple)}
			field.Description = "yes_no 是非题给两项，single 单选和 multiple 多选给 2 至 20 项。"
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
	makeTool[domain.ToolChannelTodoInput](domain.ToolChannelTodos, "查看和管理频道共有待办，不启动工作。关联 task_id 后自动跟随子区状态，未关联时可传 done。"),
	makeTool[domain.ToolPage](domain.ToolListMembers, "列出当前频道成员"),
	makeTool[domain.ToolCreateMemberInput](domain.ToolCreateMember, "管理员按职责组队。可指定已有 invite_member_id 或获准 profile_id，为已准入工作提供 task_id。多条聊天请求时传本轮 source_message_id。增员不派工，任务负责人用 delegate_work 分工"),
	makeTool[domain.ToolSendMessageInput](domain.ToolSendMessage, `In a discussion send a single substantive reply with as_reply=true. Put only your view and questions in content, never a handoff or status report. Include all selected peers in recipient_member_ids. Check list_members if needed. Private discussions stay private. If the user wants one named teammate alone to answer, the default responder may silently forward the original question with forward_question=true, content="", and one recipient. Never combine these modes. Once fully delivered, end the turn immediately so your peer can start.`),
	makeTool[domain.ToolReadAttachmentInput](domain.ToolReadAttachment, "读取已投递给你的聊天消息或本任务来源消息中的附件。从附件链接 /attachments/{attachment_id}/content 取得标识。若有 next_offset，传为 offset 继续读取。按 encoding 解码每页 content。"),
	makeTool[domain.ToolReadHistoryInput](domain.ToolReadHistory, "查本频道及全部子区。用 query 全文检索。回读时只传 source_id 或 message_id 其中一个，不带 query 和 before。长文用 source_id 续读，将 next_offset 传给 offset。"),
	makeTool[domain.ToolExplanationInput](domain.ToolPublishRunExplanation, "发布本轮的运行说明"),
	makeTool[domain.ToolCreateTaskInput](domain.ToolCreateTask, "主频道默认接话人根据本轮收到的用户原话创建子区。无需补写要求。聊天中有明确补充时，requirement_quote 必须逐字引用，引用本频道中更早的用户原话时附 requirement_message_id。指定负责人时填写 assignee_member_id。已有进展写入 handoff，handoff_files 只填项目原目录下相关文件的相对路径。"),
	makeTool[domain.ToolCoordinateTaskInput](domain.ToolCoordinateTask, "按用户要求协调本频道任务，讨论、查询进度或仅作引用时不使用本工具。按本次回执的 pause_state 报告暂停进度，requested 表示已请求暂停，paused 表示已暂停，无需重复查询。"),
	makeTool[domain.ToolConfirmWorkInputArgs](domain.ToolConfirmWorkInput, "确认已核对本轮任务输入的原话及约束"),
	makeTool[domain.ToolReadTaskProgressInput](domain.ToolReadTaskProgress, "按 task_id 查询当前频道的任务进展。默认附上当前修订中最近一条可读的工作报告和来源，可用 report_id 指定报告。"),
	makeTool[domain.ToolProposeDecisionInput](domain.ToolProposeTaskDecision, "需要用户取舍时，多题或多选用本工具。普通单题可用运行器提供的原生提问，同一问题只问一次。question 写总问题，工作中传当前 task_id。题目和选项各用稳定 id，impact 说明影响，recommended_reason 写推荐理由。成功后结束本轮，答复会送回。业务答复不授予操作权限。"),
	makeTool[domain.ToolDelegateInput](domain.ToolDelegateWork, "将局部问题交给同频道的队友处理，由负责人汇总答复。"),
	makeTool[domain.ToolHandbackInput](domain.ToolHandbackWork, "用 report 交回工作结论和依据。受托成员同时提供 task_id 和 delegation_id"),
	makeTool[domain.ToolSearchSkillsInput](domain.ToolSearchSkills, "检索可用技能"),
	makeTool[domain.ToolLoadSkillInput](domain.ToolLoadSkill, "加载指定技能或资源"),
	makeTool[domain.ToolCreateSkillDraftInput](domain.ToolCreateSkillDraft, "在当前频道保存 SKILL.md 项目技能草稿"),
}
