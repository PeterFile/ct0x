package provider

import "agentworkspace/internal/domain"

func codexActivityFrame(method string) bool {
	switch method {
	case "item/agentMessage/delta", "item/reasoning/summaryPartAdded", "item/reasoning/summaryTextDelta",
		"item/reasoning/textDelta", "item/started", "item/commandExecution/outputDelta",
		"item/mcpToolCall/progress", "item/fileChange/patchUpdated":
		return true
	default:
		return false
	}
}

func (t *codexTurnEvents) publishActivity(method string, event codexEvent) error {
	switch method {
	case "item/agentMessage/delta":
		if event.Delta == "" || !nativeID.MatchString(event.ItemID) || t.items[event.ItemID] != "" {
			return nil
		}
		replace := t.agentItem != event.ItemID
		t.agentItem = event.ItemID
		return t.activity.emit(domain.ProviderActivity{Text: event.Delta, ReplaceText: replace, Phase: domain.LiveResponding})
	case "item/reasoning/summaryPartAdded", "item/reasoning/summaryTextDelta", "item/reasoning/textDelta":
		if nativeID.MatchString(event.ItemID) {
			return t.activity.emit(domain.ProviderActivity{Phase: domain.LiveThinking})
		}
	case "item/started":
		if !nativeID.MatchString(event.Item.ID) {
			return nil
		}
		if event.Item.Type == "reasoning" {
			return t.activity.emit(domain.ProviderActivity{Phase: domain.LiveThinking})
		}
		return t.activity.codexTool(event.Item, domain.LiveToolRunning)
	case "item/commandExecution/outputDelta":
		return t.activity.tool(event.ItemID, domain.LiveCommand, domain.LiveToolRunning, domain.LiveToolDetails{Name: "commandExecution"})
	case "item/mcpToolCall/progress":
		return t.activity.tool(event.ItemID, domain.LiveConnector, domain.LiveToolRunning, domain.LiveToolDetails{})
	case "item/fileChange/patchUpdated":
		return t.activity.tool(event.ItemID, domain.LiveEdit, domain.LiveToolRunning, domain.LiveToolDetails{Name: "fileChange"})
	}
	return nil
}

func (s *activitySink) codexTool(item codexItem, state domain.LiveToolState) error {
	if state == "" || item.ID == "" || s.event == nil {
		return nil
	}
	var kind domain.LiveToolKind
	var details domain.LiveToolDetails
	switch item.Type {
	case "commandExecution":
		kind, details.Name = domain.LiveCommand, item.Type
		details.Summary = commandActivitySummary(item.Command)
		if len(item.CommandActions) == 1 && item.CommandActions[0].Type == "read" {
			kind, details.Name = domain.LiveRead, "read"
			details.Summary = s.fileSummary(item.CommandActions[0].Path)
		}
	case "fileChange":
		kind, details.Name = domain.LiveEdit, item.Type
		if len(item.Changes) == 1 {
			details.Summary = s.fileSummary(item.Changes[0].Path)
		}
	case "mcpToolCall":
		return s.connector(item.ID, item.Server, item.Tool, state)
	case "dynamicToolCall", "collabAgentToolCall":
		kind = domain.LiveTool
	default:
		return nil
	}
	return s.tool(item.ID, kind, state, details)
}

func codexCompletedToolState(item codexItem) domain.LiveToolState {
	switch item.Status {
	case "completed":
		if item.ExitCode != nil && *item.ExitCode != 0 || item.Success != nil && !*item.Success || len(item.Error) != 0 && string(item.Error) != "null" {
			return domain.LiveToolFailed
		}
		return domain.LiveToolSucceeded
	case "failed", "declined", "interrupted":
		return domain.LiveToolFailed
	default:
		return ""
	}
}
