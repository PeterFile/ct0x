package httpapi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"agentworkspace/internal/domain"
)

type toolDefinition struct {
	Name          domain.ToolName
	Schema        toolSchema
	CatalogSchema toolSchema
	decode        func(json.RawMessage) (any, error)
}

type toolSchema struct {
	validate             func(path, value string) string
	serviceValues        []string
	optional             bool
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

func makeTool[T any](name domain.ToolName) toolDefinition {
	typ := reflect.TypeFor[T]()
	schema := schemaFor(typ, true)
	return toolDefinition{
		Name: name, Schema: schema, CatalogSchema: schemaFor(typ, false),
		decode: func(raw json.RawMessage) (any, error) {
			if !utf8.Valid(raw) {
				return nil, domain.Problem{Code: domain.Invalid, Message: "工具参数必须是有效的 UTF-8 编码"}
			}
			decoder := json.NewDecoder(bytes.NewReader(raw))
			decoder.UseNumber()
			if msg := schema.accepts(decoder, ""); msg != "" {
				return nil, domain.Problem{Code: domain.Invalid, Message: msg}
			}
			if _, err := decoder.Token(); err != io.EOF {
				return nil, domain.Problem{Code: domain.Invalid, Message: "工具参数必须是单个有效的 JSON 对象，不能包含多余内容"}
			}
			var input T
			if err := json.Unmarshal(raw, &input); err != nil {
				return nil, domain.Problem{Code: domain.Invalid, Message: "工具参数无法反序列化为目标结构，请检查字段类型和格式"}
			}
			return input, nil
		},
	}
}

func validateKeyField(path, value string) string {
	if value == "" {
		return fmt.Sprintf("参数 %s 不能为空，请提供 1 到 128 UTF-8 字节的非空幂等键（不含空格、逗号、制表符或控制字符）", path)
	}
	if !utf8.ValidString(value) {
		return fmt.Sprintf("参数 %s 必须是有效的 UTF-8 字符串", path)
	}
	if len(value) > 128 {
		return fmt.Sprintf("参数 %s 超过 128 UTF-8 字节上限（当前 %d 字节），请缩短后重试", path, len(value))
	}
	if strings.ContainsAny(value, " ,\t") || strings.IndexFunc(value, unicode.IsControl) >= 0 {
		return fmt.Sprintf("参数 %s 格式无效，不能包含空格、逗号、制表符或控制字符", path)
	}
	return ""
}

func validateCursorField(path, value string) string {
	if !utf8.ValidString(value) {
		return fmt.Sprintf("参数 %s 必须是有效的 UTF-8 字符串", path)
	}
	if len(value) > 2048 {
		return fmt.Sprintf("参数 %s 超过 2048 UTF-8 字节上限（当前 %d 字节），请传入有效的分页游标", path, len(value))
	}
	if strings.IndexFunc(value, unicode.IsControl) >= 0 {
		return fmt.Sprintf("参数 %s 不能包含控制字符，请直接传入上一次返回的 next_cursor", path)
	}
	return ""
}

func schemaFor(t reflect.Type, descriptions bool) toolSchema {
	switch t.Kind() {
	case reflect.Pointer:
		return schemaFor(t.Elem(), descriptions)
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
			child := schemaFor(field.Type, descriptions)
			describeToolField(t, name, &child)
			if !descriptions {
				child.Description = ""
			}
			switch name {
			case "around":
				child.Minimum, child.Maximum = 1, domain.MaxHistoryAround
			case "limit":
				child.Minimum, child.Maximum = 1, 200
				if t == reflect.TypeFor[domain.ToolReadHistoryInput]() {
					child.Maximum = domain.MaxHistoryLimit
				}
			case "before", "after":
				child.validate = validateCursorField
			case "length":
				child.Minimum, child.Maximum = 1, domain.MaxWorkspaceReadChunkBytes
			case "idempotency_key":
				child.validate = validateKeyField
			}
			if options == "omitempty" {
				child.optional = true
			} else {
				schema.Required = append(schema.Required, name)
			}
			fields[name] = child
		}
		return schema
	case reflect.Slice:
		child := schemaFor(t.Elem(), descriptions)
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
	switch name {
	case "depends_on":
		field.Description = "Wait for all listed earlier delegation IDs in this task or owner for the task owner's ready output. Omit for independent work."
	case "ready_for_dependents":
		field.Description = "Only the task owner may set true when the output in a partial report is ready for dependent work."
	}
	switch parent {
	case reflect.TypeFor[domain.ToolChannelTodoInput]():
		if name == "action" {
			field.Enum = []string{"list", "add", "update"}
			field.Description = "Use list to browse pages, add with title, or update with todo_id. Writes require idempotency_key."
		}
	case reflect.TypeFor[domain.ToolCreateTaskInput]():
		if name == "title" {
			field.Description = "Concise short task and subarea name in the user's language summarizing the action and target, like a brief chat title; do not copy the full user request verbatim."
		}
	case reflect.TypeFor[domain.ToolCoordinateTaskInput]():
		switch name {
		case "action":
			field.Enum = []string{"append", "pause", "resume"}
			field.serviceValues = []string{"cancel"}
			field.Description = "Use append to add a requirement. Reopen a completed task only on explicit request. Use pause to request a pause and resume when the user asks to continue. In a subarea, only append is available."
		case "source_message_id":
			field.Description = "Both append and resume require the ID of the user's original message from this turn."
		case "correction":
			field.Description = "Optional course correction for pause only."
		}
	case reflect.TypeFor[domain.ToolDelegateInput]():
		if name == "question" {
			field.Description = fmt.Sprintf("Use at most %d UTF-8 bytes. Cite files relative to task_artifacts.read_dir.", domain.MaxDelegationQuestionBytes)
		}
	case reflect.TypeFor[domain.ToolHandbackInput]():
		switch name {
		case "delegation_id":
			field.Description = "Required for delegates returning a delegated contribution; task owners must omit delegation_id."
		case "outcome":
			field.Enum = []string{string(domain.TaskPartial), string(domain.TaskBlocked), string(domain.TaskCompleted)}
			field.serviceValues = []string{string(domain.TaskReview)}
			field.Description = "Task owners only: partial, blocked, or completed (omitted means partial). Delegates must omit outcome."
		case "report":
			field.Description = fmt.Sprintf("Conclusion, evidence and paths relative to task_artifacts.read_dir. Limit %d UTF-8 bytes.", domain.MaxHandbackReportBytes)
		}
	case reflect.TypeFor[domain.ToolReadHistoryInput]():
		switch name {
		case "query":
			field.Description = fmt.Sprintf("At most %d UTF-8 bytes and %d whitespace-separated terms.", domain.MaxHistoryQueryBytes, domain.MaxHistoryQueryTerms)
		case "after_sequence":
			field.Description = "Only return public messages with a higher sequence number. Omit source_id and message_id."
		case "kind":
			field.Enum = []string{"message", "task", "report", "execution", "experience"}
			field.Description = "Filter by source type. Omit to search all types with query."
		case "around":
			field.Description = "Include nearby entries for a message or execution in the same conversation or run."
		case "limit":
			field.Description = fmt.Sprintf("Records per page. Defaults to %d.", domain.DefaultHistoryLimit)
		case "source_id":
			field.Description = "Exact record identifier in <kind>:<id> format (message:<id>, task:<id>, report:<id>, execution:<id>, or experience:<id>). Omit query and before."
		case "message_id":
			field.Description = "Shortcut to read one message record by ID. Omit source_id, query, and before."
		case "offset":
			field.Description = "Rune offset for continuing a truncated record read with source_id or message_id."
		}
	case reflect.TypeFor[domain.ToolProposeMemoryInput]():
		switch name {
		case "content":
			field.Description = fmt.Sprintf("Proposed reference, up to %d UTF-8 bytes.", domain.MaxMemoryCandidateBytes)
		case "source":
			field.Description = fmt.Sprintf("Origin of this reference, up to %d UTF-8 bytes.", domain.MaxMemorySourceBytes)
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

func fieldLabel(path string) string {
	if path == "" {
		return "参数"
	}
	return "参数 " + path
}

func tokenTypeLabel(token json.Token) string {
	switch v := token.(type) {
	case nil:
		return "null"
	case bool:
		return "boolean"
	case json.Number:
		return "number"
	case string:
		return "string"
	case json.Delim:
		if v == '{' {
			return "object"
		}
		if v == '[' {
			return "array"
		}
		return string(v)
	default:
		return fmt.Sprintf("%T", token)
	}
}

func (s toolSchema) accepts(decoder *json.Decoder, path string) string {
	label := fieldLabel(path)
	token, err := decoder.Token()
	if err != nil {
		return fmt.Sprintf("%s JSON 格式无效，请检查语法后重试", label)
	}
	switch s.Type {
	case "object":
		if token != json.Delim('{') {
			return fmt.Sprintf("%s 必须是 JSON 对象（object），当前为 %s", label, tokenTypeLabel(token))
		}
		seen := make(map[string]bool)
		for decoder.More() {
			key, err := decoder.Token()
			name, ok := key.(string)
			if err != nil || !ok {
				return fmt.Sprintf("%s 包含无效的字段名，请检查 JSON 对象格式", label)
			}
			childPath := name
			if path != "" {
				childPath = path + "." + name
			}
			if seen[name] {
				return fmt.Sprintf("参数 %s 重复出现，每个字段只能提供一次", childPath)
			}
			child, ok := (*s.Properties)[name]
			if !ok {
				allowed := make([]string, 0, len(*s.Properties))
				for k := range *s.Properties {
					allowed = append(allowed, k)
				}
				slices.Sort(allowed)
				return fmt.Sprintf("参数 %s 为未知字段，请移除该字段。可用字段为 %s", childPath, strings.Join(allowed, "、"))
			}
			if msg := child.accepts(decoder, childPath); msg != "" {
				return msg
			}
			seen[name] = true
		}
		var missing []string
		for _, name := range s.Required {
			if !seen[name] {
				if path != "" {
					missing = append(missing, path+"."+name)
				} else {
					missing = append(missing, name)
				}
			}
		}
		if len(missing) > 0 {
			return fmt.Sprintf("%s 缺少必填字段：%s，请补充后重试", label, strings.Join(missing, "、"))
		}
		if _, err = decoder.Token(); err != nil {
			return fmt.Sprintf("%s 缺少对象结束符，请检查 JSON 语法", label)
		}
		return ""
	case "array":
		if token != json.Delim('[') {
			return fmt.Sprintf("%s 必须是数组（array），当前为 %s", label, tokenTypeLabel(token))
		}
		for i := 0; decoder.More(); i++ {
			itemPath := fmt.Sprintf("%s[%d]", path, i)
			if msg := s.Items.accepts(decoder, itemPath); msg != "" {
				return msg
			}
		}
		if _, err = decoder.Token(); err != nil {
			return fmt.Sprintf("%s 缺少数组结束符，请检查 JSON 语法", label)
		}
		return ""
	case "integer":
		number, ok := token.(json.Number)
		if !ok {
			return fmt.Sprintf("%s 必须是整数（integer），当前为 %s", label, tokenTypeLabel(token))
		}
		n, err := strconv.ParseInt(string(number), 10, 64)
		if err != nil {
			return fmt.Sprintf("%s 必须是有效整数，当前值 %q 无法解析为整数", label, string(number))
		}
		if n < int64(s.Minimum) || (s.Maximum != 0 && n > int64(s.Maximum)) {
			if s.Maximum != 0 {
				return fmt.Sprintf("%s 超出允许范围：当前值为 %d，允许范围为 %d 到 %d", label, n, s.Minimum, s.Maximum)
			}
			return fmt.Sprintf("%s 不能小于 %d，当前值为 %d", label, s.Minimum, n)
		}
		return ""
	case "boolean":
		if _, ok := token.(bool); !ok {
			return fmt.Sprintf("%s 必须是布尔值（boolean），当前为 %s", label, tokenTypeLabel(token))
		}
		return ""
	case "string":
		text, ok := token.(string)
		if !ok {
			return fmt.Sprintf("%s 必须是字符串（string），当前为 %s", label, tokenTypeLabel(token))
		}
		if len(s.Enum) > 0 && !(s.optional && text == "") {
			if !slices.Contains(s.Enum, text) && !slices.Contains(s.serviceValues, text) {
				return fmt.Sprintf("%s 取值 %q 无效，允许值为：%s", label, text, strings.Join(s.Enum, "、"))
			}
		}
		if s.validate != nil {
			return s.validate(path, text)
		}
		return ""
	default:
		return fmt.Sprintf("%s 类型不受支持", label)
	}
}

var memberTools = [...]toolDefinition{
	makeTool[domain.ToolChannelTodoInput](domain.ToolChannelTodos),
	makeTool[domain.ToolPage](domain.ToolListMembers),
	makeTool[domain.ToolCreateMemberInput](domain.ToolCreateMember),
	makeTool[domain.ToolSendMessageInput](domain.ToolSendMessage),
	makeTool[domain.ToolReadAttachmentInput](domain.ToolReadAttachment),
	makeTool[domain.ToolReadHistoryInput](domain.ToolReadHistory),
	makeTool[domain.ToolExplanationInput](domain.ToolPublishRunExplanation),
	makeTool[domain.ToolCreateTaskInput](domain.ToolCreateTask),
	makeTool[domain.ToolCoordinateTaskInput](domain.ToolCoordinateTask),
	makeTool[domain.ToolConfirmWorkInputArgs](domain.ToolConfirmWorkInput),
	makeTool[domain.ToolReadTaskProgressInput](domain.ToolReadTaskProgress),
	makeTool[domain.ToolProposeDecisionInput](domain.ToolProposeTaskDecision),
	makeTool[domain.ToolProposeMemoryInput](domain.ToolProposeMemory),
	makeTool[domain.ToolDelegateInput](domain.ToolDelegateWork),
	makeTool[domain.ToolHandbackInput](domain.ToolHandbackWork),
	makeTool[domain.ToolSearchSkillsInput](domain.ToolSearchSkills),
	makeTool[skillRead](domain.ToolLoadSkill),
	makeTool[domain.ToolCreateSkillDraftInput](domain.ToolCreateSkillDraft),
}
