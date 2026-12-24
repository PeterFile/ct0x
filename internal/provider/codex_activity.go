package provider

import (
	"fmt"
	"strings"

	"agentworkspace/internal/domain"
)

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
	case "item/reasoning/summaryPartAdded":
		if nativeID.MatchString(event.ItemID) {
			return t.activity.emit(domain.ProviderActivity{Phase: domain.LiveThinking})
		}
	case "item/reasoning/summaryTextDelta", "item/reasoning/textDelta":
		if nativeID.MatchString(event.ItemID) {
			if strings.TrimSpace(event.Delta) != "" {
				if t.reasoningDeltas == nil {
					t.reasoningDeltas = make(map[string]bool)
				}
				if len(t.reasoningDeltas) < 256 {
					t.reasoningDeltas[event.ItemID] = true
				}
			}
			return t.activity.emit(domain.ProviderActivity{Phase: domain.LiveThinking, PhaseSummary: event.Delta})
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
		details.Detail = traceCommandDetail(item.Command)
		if len(item.CommandActions) == 1 && item.CommandActions[0].Type == "read" {
			kind, details.Name = domain.LiveRead, "read"
			details.Summary = s.fileSummary(item.CommandActions[0].Path)
			details.Detail = details.Summary
		}
		if state == domain.LiveToolFailed {
			details.Error = traceErrorText(item.Error, item.ExitCode)
		}
	case "fileChange":
		kind, details.Name = domain.LiveEdit, item.Type
		if len(item.Changes) == 1 {
			details.Summary = s.fileSummary(item.Changes[0].Path)
			details.Detail = details.Summary
		} else if len(item.Changes) > 1 {
			var paths []string
			for _, change := range item.Changes {
				if p := s.fileSummary(change.Path); p != "" {
					paths = append(paths, p)
					if len(paths) == 2 {
						break
					}
				}
			}
			if len(paths) > 0 {
				if len(item.Changes) > len(paths) {
					details.Detail = fmt.Sprintf("%s 等 %d 个文件", strings.Join(paths, ", "), len(item.Changes))
				} else {
					details.Detail = strings.Join(paths, ", ")
				}
			}
		}
		if state == domain.LiveToolFailed {
			details.Error = traceErrorText(item.Error, nil)
		}
	case "mcpToolCall":
		return s.connectorWithMeta(item.ID, item.Server, item.Tool, item.Arguments, item.Error, state)
	case "dynamicToolCall", "collabAgentToolCall":
		kind = domain.LiveTool
		if state == domain.LiveToolFailed {
			details.Error = traceErrorText(item.Error, nil)
		}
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
