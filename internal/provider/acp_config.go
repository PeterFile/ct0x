package provider

import (
	"encoding/json"
	"errors"
	"slices"

	"agentworkspace/internal/domain"
)

type acpConfigOption struct {
	id, category, kind, current string
	values                      []string
}

type acpSetting struct {
	category, label, value, id string
}

func (a *acpDriver) configure(req domain.RunRequest, session json.RawMessage) (adapterResult, error) {
	var settings []acpSetting
	if req.Model != "" {
		settings = append(settings, acpSetting{category: "model", label: "模型", value: req.Model})
	}
	if req.ThinkingLevel != "" {
		settings = append(settings, acpSetting{category: "thought_level", label: "推理级别", value: req.ThinkingLevel})
	}
	options, err := readACPConfig(session, false)
	if err != nil {
		return acpConfigError("返回了无效的" + settings[0].label + "配置")
	}
	for i := range settings {
		setting := &settings[i]
		option := selectACPConfig(options, setting.category)
		setting.id = option.id
		if option.current == setting.value {
			continue
		}
		if !slices.Contains(option.values, setting.value) {
			return acpConfigError("不支持指定的" + setting.label)
		}
		params := struct {
			SessionID string `json:"sessionId"`
			ConfigID  string `json:"configId"`
			Value     string `json:"value"`
		}{SessionID: a.session, ConfigID: option.id, Value: setting.value}
		var reply json.RawMessage
		a.receipt.WriteEvidence = ""
		if err := a.call("session/set_config_option", params, &reply); err != nil {
			if errors.Is(err, errACPRejected) {
				return acpConfigError("拒绝应用" + setting.label + "设置")
			}
			return acpSetupError(err)
		}
		options, err = readACPConfig(reply, true)
		if err != nil {
			return acpConfigError("返回了无效的" + setting.label + "配置回执")
		}
		for _, applied := range settings[:i+1] {
			if !slices.ContainsFunc(options, func(option acpConfigOption) bool {
				return option.id == applied.id && option.current == applied.value
			}) {
				return acpConfigError("未确认" + applied.label + "设置")
			}
		}
	}
	a.model = selectACPConfig(options, "model").current
	return adapterResult{}, nil
}

func acpConfigError(message string) (adapterResult, error) {
	reason := "ACP 提供方" + message
	return adapterResult{state: domain.RunNotStarted, reason: reason}, domain.Problem{Code: domain.Unavailable, Message: reason}
}

func readACPConfig(raw json.RawMessage, required bool) ([]acpConfigOption, error) {
	var options []acpConfigOption
	if err := (acpFields{"configOptions": &options}).UnmarshalJSON(raw); err != nil || (required && options == nil) {
		return nil, protocolError
	}
	seen := make(map[string]struct{}, len(options))
	for _, option := range options {
		if _, duplicate := seen[option.id]; duplicate {
			return nil, protocolError
		}
		seen[option.id] = struct{}{}
	}
	return options, nil
}

func selectACPConfig(options []acpConfigOption, category string) acpConfigOption {
	var uncategorized acpConfigOption
	for _, option := range options {
		if option.kind != "select" {
			continue
		}
		if option.category == category {
			return option
		}
		if option.category == "" && option.id == category {
			uncategorized = option
		}
	}
	return uncategorized
}

func (option *acpConfigOption) UnmarshalJSON(raw []byte) error {
	var current, choices json.RawMessage
	fields := acpFields{"id": &option.id, "category": &option.category, "type": &option.kind, "currentValue": &current, "options": &choices}
	if err := fields.UnmarshalJSON(raw); err != nil || option.id == "" || option.kind == "" {
		return protocolError
	}
	if option.kind != "select" {
		return nil
	}
	if err := json.Unmarshal(current, &option.current); err != nil || option.current == "" {
		return protocolError
	}
	values, err := readACPSelectValues(choices, true)
	if err != nil {
		return err
	}
	option.values = values
	return nil
}

func readACPSelectValues(raw json.RawMessage, allowGroups bool) ([]string, error) {
	var entries []json.RawMessage
	if err := json.Unmarshal(raw, &entries); err != nil || entries == nil {
		return nil, protocolError
	}
	values := make([]string, 0, len(entries))
	var grouped bool
	for i, entry := range entries {
		var value, group string
		var children json.RawMessage
		fields := acpFields{"value": &value, "group": &group, "options": &children}
		if err := fields.UnmarshalJSON(entry); err != nil {
			return nil, protocolError
		}
		isGroup := group != ""
		if i != 0 && grouped != isGroup {
			return nil, protocolError
		}
		grouped = isGroup
		if isGroup && allowGroups && value == "" {
			nested, err := readACPSelectValues(children, false)
			if err != nil {
				return nil, err
			}
			values = append(values, nested...)
		} else if !isGroup && value != "" && children == nil {
			values = append(values, value)
		} else {
			return nil, protocolError
		}
	}
	return values, nil
}
