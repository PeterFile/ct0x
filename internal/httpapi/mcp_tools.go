package httpapi

import (
	"bytes"
	"encoding/json"
	"maps"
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

func memberSubmitTool() toolDefinition {
	definition := makeTool[domain.ToolSubmitInput](domain.ToolSubmitResult, "提交当前任务尝试的结果，填写摘要和幂等键，可选附上已发布的成果版本。工作树变更随提交进入验收。")
	advertised := maps.Clone(*definition.Schema.Properties)
	delete(advertised, "task_id")
	definition.Schema.Properties = &advertised
	return definition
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
			child := schemaFor(field.Type)
			if field.Type == reflect.TypeFor[domain.QuestionKind]() {
				child.Enum = []string{string(domain.QuestionYesNo), string(domain.QuestionSingle), string(domain.QuestionMultiple)}
			}
			switch name {
			case "limit":
				child.Minimum, child.Maximum = 1, 200
			case "before", "after":
				child.validate = func(value string) bool { return bounded(value, 2048) }
			case "length":
				child.Minimum, child.Maximum = 1, domain.MaxWorkspaceReadChunkBytes
			case "encoding":
				child.Enum = []string{"base64"}
				child.validate = func(value string) bool { return value == "base64" }
			case "idempotency_key":
				child.validate = validKey
			case "policy_operation":
				child.Enum = []string{string(domain.TextWork), string(domain.ReadOnlyInvestigation), string(domain.WorkspaceWrite)}
				child.validate = func(value string) bool {
					switch domain.PolicyOperation(value) {
					case domain.TextWork, domain.ReadOnlyInvestigation, domain.WorkspaceWrite:
						return true
					default:
						return false
					}
				}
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

var memberTools = [domain.MemberToolCount]toolDefinition{
	makeTool[domain.ToolPage](domain.ToolListMembers, "列出当前频道成员"),
	makeTool[domain.ToolCreateMemberInput](domain.ToolCreateMember, "管理员按职责组队。可指定已有 invite_member_id 或获准 profile_id，为已准入工作提供 task_id。多条聊天请求时传本轮 source_message_id。增员不派工，任务负责人用 delegate_work 分工"),
	makeTool[domain.ToolSendMessageInput](domain.ToolSendMessage, "在当前频道发言。需要队友回复时，用 list_members 查成员 ID，再传入 recipient_member_ids"),
	makeTool[domain.ToolPage](domain.ToolReadChannel, "读取当前频道"),
	makeTool[domain.ToolSearchHistoryInput](domain.ToolSearchHistory, "检索当前频道的历史消息"),
	makeTool[domain.ToolReadAttachmentInput](domain.ToolReadAttachment, "读取已投递给你的聊天消息或本任务来源消息中的附件。从附件链接 /attachments/{attachment_id}/content 取得标识。若有 next_offset，传为 offset 继续读取。按 encoding 解码每页 content。"),
	makeTool[domain.ToolReadHistoryInput](domain.ToolReadHistory, "读取当前频道的历史消息"),
	makeTool[domain.ToolExplanationInput](domain.ToolPublishRunExplanation, "发布本轮的运行说明"),
	makeTool[domain.ToolCreateTaskInput](domain.ToolCreateTask, "根据本轮收到的用户原话提出任务。已有只读调查预授权时，先发本轮报告，再用 source_message_id 指向报告并指定 workspace_need 为 read_only_investigation。开工由服务端校验授权"),
	makeTool[domain.ToolConfirmWorkInputArgs](domain.ToolConfirmWorkInput, "确认已核对本轮任务输入的原话及约束"),
	makeTool[domain.ToolReadTaskProgressInput](domain.ToolReadTaskProgress, "只读查询当前频道的任务进展。用 task_id 和 report_id 回查获准的报告原文与固定成果版本"),
	makeTool[domain.ToolProposeDecisionInput](domain.ToolProposeTaskDecision, "仅在需要用户取舍时提问。question 写总问题，items 可合并多题，题目和选项各有稳定 id。yes_no 给两项，single 单选，multiple 多选。用 impact 说明影响，推荐项填写 recommended_reason。工作中传当前 task_id，成功后结束本轮，答复会送回。普通选择不授予权限。"),
	makeTool[domain.ToolDelegateInput](domain.ToolDelegateWork, "委派工作。directory_read 可将获准目录中的相对目录以只读方式下放；directory_write 可在不超出自身写权限前提下将相对子目录写权限下放给受托成员（等待当前写执行结算后唤醒）。"),
	makeTool[domain.ToolHandbackInput](domain.ToolHandbackWork, "交回工作"),
	memberSubmitTool(),
	makeTool[domain.ToolPublishInput](domain.ToolPublishArtifact, "用 content 发布额外成果版本。工作树原生修改可直接通过 submit_result 提交。"),
	makeTool[domain.ToolWriteWorkspaceFileInput](domain.ToolWriteWorkspaceFile, "用 write_grant_id 和相对 path 写入整个文本文件。覆盖时需传入 read_workspace_file 返回的 revision 或整文件 expected_hash，否则只允许新建文件。"),
	makeTool[domain.ToolEditWorkspaceFileInput](domain.ToolEditWorkspaceFile, "修改获准工作区中的普通文件。传入 read_workspace_file 返回的 revision 或整文件 expected_hash，以 base64 提供替换字节，offset 和 delete_bytes 按字节计算。不传版本时仅新建不存在的文件，缺失的父目录与文件一起创建。"),
	makeTool[domain.ToolDeleteWorkspaceFileInput](domain.ToolDeleteWorkspaceFile, "删除同一获准工作区中的普通文件。传入 read_workspace_file 返回的 revision。"),
	makeTool[domain.ToolRenameWorkspaceFileInput](domain.ToolRenameWorkspaceFile, "在同一获准工作区内移动或重命名普通文件。传入 read_workspace_file 返回的 revision。目标父目录须存在，目标文件不得已存在。"),
	makeTool[domain.ToolReadArtifactInput](domain.ToolReadArtifact, "按 artifact_id 和 version_id 读取获准的成果版本。跨频道读取时需提供对应的 read_grant_id。"),
	makeTool[domain.ToolReadWorkspaceFileInput](domain.ToolReadWorkspaceFile, "用 read_grant_id 和相对 path 读取获准的工作区文件。用 length 指定分块字节数。续读须传回 next_offset 作为 offset，并沿用 revision。按 chunk_encoding 处理 text 或 base64。需要统一取得 Base64 时填写 encoding=base64。"),
	makeTool[domain.ToolListWorkspaceDirectoryInput](domain.ToolListWorkspaceDirectory, "按 read_grant_id 列出获准目录的直接子项。path 默认为根目录。续页须传回 next_after 作为 after，并沿用 revision。"),
	makeTool[domain.ToolSearchSkillsInput](domain.ToolSearchSkills, "检索可用技能"),
	makeTool[domain.ToolLoadSkillInput](domain.ToolLoadSkill, "加载指定技能或资源"),
	makeTool[domain.ToolSearchExperiencesInput](domain.ToolSearchExperiences, "检索当前权限范围内的项目经验"),
	makeTool[domain.ToolRecordExperienceInput](domain.ToolRecordExperience, "登记与已接纳提交摘要一致的项目经验。没有确切验收或确认回执时，省略证据编号，将明确的结论提请用户确认。"),
	makeTool[domain.ToolCreateSkillDraftInput](domain.ToolCreateSkillDraft, "在当前频道保存 SKILL.md 项目技能草稿"),
}

var verifierTools = [domain.VerifierToolCount]toolDefinition{
	makeTool[domain.ToolVerifierReadArtifactInput](domain.ToolReadArtifact, "读取此提交钉选的成果版本。可用 length 指定分块字节数。返回 next_offset 时，用它作为 offset，并传回 revision 继续读。按 encoding 解码每一页的 content。需要统一取得 Base64 时填写 encoding=base64。"),
	makeTool[domain.ToolRecordVerificationInput](domain.ToolRecordVerification, "登记该提交的独立验证结论和证据"),
}
