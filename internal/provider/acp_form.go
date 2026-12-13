package provider

import (
	"bytes"
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"agentworkspace/internal/domain"
)

type acpForm struct {
	message string
	fields  []acpField
}

type acpField struct {
	name     string
	custom   string
	question domain.QuestionItem
	values   []string
}

var privateACPField = regexp.MustCompile(`(?i)(password|passphrase|secret|authorization|permission|credential|token|recovery[ _-]?code|credit[ _-]?card|\botp\b|(?:ssh|api|private)[ _-]?key|one[ _-]?time[ _-]?code|密码|口令|密钥|令牌|验证码|授权|审批|凭据|私钥)`)

func readACPForm(raw json.RawMessage, message string) (acpForm, error) {
	var kind string
	var props json.RawMessage
	var required []string
	var form acpForm
	if strings.TrimSpace(message) == "" || privateACPField.MatchString(message) || decodeExactJSONObject(raw, acpFields{"type": &kind, "properties": &props, "required": &required}, false) != nil || kind != "object" {
		return form, domain.Invalid
	}
	form.message = message
	dec := json.NewDecoder(bytes.NewReader(props))
	if start, err := dec.Token(); err != nil || start != json.Delim('{') {
		return form, domain.Invalid
	}
	seen := map[string]bool{}
	custom := map[string]string{}
	for dec.More() {
		token, err := dec.Token()
		name, ok := token.(string)
		if err != nil || !ok || !nativeID.MatchString(name) || seen[name] || privateACPField.MatchString(name) || len(seen) >= 24 {
			return form, domain.Invalid
		}
		seen[name] = true
		var field json.RawMessage
		if dec.Decode(&field) != nil {
			return form, domain.Invalid
		}
		parsed, err := readACPField(field, name)
		if err != nil {
			return form, err
		}
		if base, ok := strings.CutSuffix(name, "_custom"); ok {
			if len(parsed.values) != 0 || slices.Contains(required, name) {
				return form, domain.Invalid
			}
			custom[base] = name
			continue
		}
		parsed.question.ID = domain.ID("q" + strconv.Itoa(len(form.fields)+1))
		form.fields = append(form.fields, parsed)
	}
	if end, err := dec.Token(); err != nil || end != json.Delim('}') || len(form.fields) == 0 || len(form.fields) > 12 {
		return form, domain.Invalid
	}
	for _, key := range required {
		if !seen[key] {
			return form, domain.Invalid
		}
	}
	for i := range form.fields {
		field := &form.fields[i]
		if field.question.Text == "" {
			if len(form.fields) != 1 {
				return form, domain.Invalid
			}
			field.question.Text = message
		}
		if key := custom[field.name]; key != "" {
			if len(field.values) == 0 || field.question.Kind == domain.QuestionYesNo || slices.Contains(required, field.name) {
				return form, domain.Invalid
			}
			field.custom = key
			delete(custom, field.name)
		}
		if len(field.values) == 0 {
			if len(form.fields) != 1 {
				return form, domain.Invalid
			}
			if text := field.question.Text; text != form.message {
				form.message += "\n" + text
			}
		}
	}
	if len(custom) != 0 {
		return form, domain.Invalid
	}
	return form, nil
}

func readACPField(raw json.RawMessage, name string) (acpField, error) {
	f := acpField{name: name}
	var kind, title, description string
	var choices []json.RawMessage
	var values []string
	var items json.RawMessage
	if decodeExactJSONObject(raw, acpFields{"type": &kind, "title": &title, "description": &description, "oneOf": &choices, "enum": &values, "items": &items}, false) != nil || privateACPField.MatchString(title+" "+description) {
		return f, domain.Invalid
	}
	q := &f.question
	q.Text = strings.TrimSpace(description)
	if q.Text == "" {
		q.Text = strings.TrimSpace(title)
	}

	switch kind {
	case "boolean":
		if items != nil || choices != nil || values != nil {
			return f, domain.Invalid
		}
		q.Kind = domain.QuestionYesNo
		q.Options = []domain.QuestionOption{{ID: "o1", Label: "是"}, {ID: "o2", Label: "否"}}
		f.values = []string{"true", "false"}
		return f, nil
	case "array":
		if choices != nil || values != nil || decodeExactJSONObject(items, acpFields{"anyOf": &choices, "enum": &values}, false) != nil {
			return f, domain.Invalid
		}
		q.Kind = domain.QuestionMultiple
	case "string":
		if items != nil {
			return f, domain.Invalid
		}
		if choices == nil && values == nil {
			return f, nil
		}
		q.Kind = domain.QuestionSingle
	default:
		return f, domain.Invalid
	}
	if (choices == nil) == (values == nil) || len(choices)+len(values) < 2 || len(choices)+len(values) > 20 {
		return f, domain.Invalid
	}
	for i := 0; i < len(choices)+len(values); i++ {
		var value, label, impact string
		if choices == nil {
			value = values[i]
		} else if decodeExactJSONObject(choices[i], acpFields{"const": &value, "title": &label, "description": &impact}, false) != nil {
			return f, domain.Invalid
		}
		if label == "" {
			label = value
		}
		if strings.TrimSpace(value) == "" || slices.Contains(f.values, value) || privateACPField.MatchString(label+" "+impact) || privateACPField.MatchString(value) {
			return f, domain.Invalid
		}
		f.values = append(f.values, value)
		q.Options = append(q.Options, domain.QuestionOption{ID: domain.ID("o" + strconv.Itoa(i+1)), Label: label, Impact: impact})
	}
	return f, nil
}

func (f acpForm) answer(answer domain.NativeAnswer) (map[string]any, error) {
	values := make(map[string]any)
	if len(answer.Answers) == 0 {
		if strings.TrimSpace(answer.Text) == "" {
			return nil, domain.Invalid
		}
		field := f.fields[0]
		switch {
		case len(field.values) == 0:
			values[field.name] = answer.Text
		case field.custom != "":
			for _, other := range f.fields[1:] {
				if other.custom == "" {
					return nil, domain.Invalid
				}
			}
			values[field.custom] = answer.Text
		default:
			if len(f.fields) == 1 {
				for _, option := range field.question.Options {
					if option.Label == strings.TrimSpace(answer.Text) {
						answer.Answers = []domain.QuestionAnswer{{QuestionID: field.question.ID, OptionIDs: []domain.ID{option.ID}}}
					}
				}
			}
			if len(answer.Answers) == 0 {
				return nil, domain.Invalid
			}
		}
		if len(values) > 0 {
			return values, nil
		}
	}
	if len(answer.Answers) != len(f.fields) {
		return nil, domain.Invalid
	}
	for i, field := range f.fields {
		a := answer.Answers[i]
		if field.question.ID != a.QuestionID || len(a.OptionIDs) == 0 && strings.TrimSpace(a.Text) == "" || a.Text != "" && field.custom == "" {
			return nil, domain.Invalid
		}
		var chosen []string
		var label string
		for j, option := range field.question.Options {
			if slices.Contains(a.OptionIDs, option.ID) {
				chosen = append(chosen, field.values[j])
				label = option.Label
			}
		}
		if len(chosen) != len(a.OptionIDs) || len(chosen) > 1 && field.question.Kind != domain.QuestionMultiple {
			return nil, domain.Invalid
		}
		if a.Text != "" {
			extra := a.Text
			if field.question.Kind == domain.QuestionSingle && label != "" {
				extra = label + "，" + extra
				chosen = nil
			}
			values[field.custom] = extra
		}
		if len(chosen) > 0 {
			switch field.question.Kind {
			case domain.QuestionMultiple:
				values[field.name] = chosen
			case domain.QuestionYesNo:
				values[field.name] = chosen[0] == "true"
			case domain.QuestionSingle:
				values[field.name] = chosen[0]
			}
		}
	}
	return values, nil
}
