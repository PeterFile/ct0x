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
		if kind := codexToolKind(event.Item.Type); kind != "" {
			return t.activity.tool(event.Item.ID, kind, domain.LiveToolRunning)
		}
	case "item/commandExecution/outputDelta":
		return t.activity.tool(event.ItemID, domain.LiveCommand, domain.LiveToolRunning)
	case "item/mcpToolCall/progress":
		return t.activity.tool(event.ItemID, domain.LiveConnector, domain.LiveToolRunning)
	case "item/fileChange/patchUpdated":
		return t.activity.tool(event.ItemID, domain.LiveEdit, domain.LiveToolRunning)
	}
	return nil
}

func codexToolKind(itemType string) domain.LiveToolKind {
	switch itemType {
	case "commandExecution":
		return domain.LiveCommand
	case "fileChange":
		return domain.LiveEdit
	case "mcpToolCall":
		return domain.LiveConnector
	case "dynamicToolCall", "collabAgentToolCall":
		return domain.LiveTool
	default:
		return ""
	}
}

func codexCompletedToolState(item codexItem) domain.LiveToolState {
	switch item.Status {
	case "completed":
		if item.ExitCode != nil && *item.ExitCode != 0 {
			return domain.LiveToolFailed
		}
		return domain.LiveToolSucceeded
	case "failed", "declined", "interrupted":
		return domain.LiveToolFailed
	default:
		return ""
	}
}
