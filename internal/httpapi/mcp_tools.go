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
	Name          domain.ToolName
	Schema        toolSchema
	CatalogSchema toolSchema
	decode        func(json.RawMessage) (any, bool)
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

func makeTool[T any](name domain.ToolName) toolDefinition {
	typ := reflect.TypeFor[T]()
	schema := schemaFor(typ, true)
	return toolDefinition{
		Name: name, Schema: schema, CatalogSchema: schemaFor(typ, false),
		decode: func(raw json.RawMessage) (any, bool) {
			var input T
			decoder := json.NewDecoder(bytes.NewReader(raw))
			decoder.UseNumber()
			if !utf8.Valid(raw) || !schema.accepts(decoder) || json.Unmarshal(raw, &input) != nil {
				return nil, false
			}
			return input, true
		},
	}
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
			field.Description = "Use append to add a requirement. Reopen a completed task only on explicit request. Use pause to request a pause and resume when the user asks to continue. In a subarea, only append is available."
		case "source_message_id":
			field.Description = "Both append and resume require the ID of the user's original message from this turn."
		case "correction":
			field.Description = "Optional course correction for pause only."
		}
	case reflect.TypeFor[domain.ToolReadHistoryInput]():
		switch name {
		case "after_sequence":
			field.Description = "Only return public messages with a higher sequence number. Omit source_id and message_id."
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
	makeTool[domain.ToolDelegateInput](domain.ToolDelegateWork),
	makeTool[domain.ToolHandbackInput](domain.ToolHandbackWork),
	makeTool[domain.ToolSearchSkillsInput](domain.ToolSearchSkills),
	makeTool[domain.ToolLoadSkillInput](domain.ToolLoadSkill),
	makeTool[domain.ToolCreateSkillDraftInput](domain.ToolCreateSkillDraft),
}
