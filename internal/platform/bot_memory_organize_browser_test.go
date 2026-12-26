package platform_test

import (
	"os"
	"reflect"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestBotMemoryOrganizeBrowser(t *testing.T) {
	if os.Getenv("AW_RUN_BOT_MEMORY_ORGANIZE_E2E") != "1" {
		t.Skip("设置 AW_RUN_BOT_MEMORY_ORGANIZE_E2E=1 检查 Bot 记忆整理预览、确认和整批撤销")
	}
	f := newFixture(t)
	bot := f.documentBot(t, "林星")
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	doc := f.readDocument(t, bot, domain.MemoryDocument)
	const note = "周报保留原始页码。  "
	memory := f.writeMemoryFile(t, doc, note+"\r\n\r\n"+note+"\r\n")
	proposal := f.memoryProposal(t, bot)
	channel := domain.MemoryAction{Action: "save", Content: "部门汇总按周四排班。", ProjectID: f.scope.ProjectID, ChannelID: f.scope.ChannelID}
	expired := time.Date(2020, 2, 29, 23, 55, 0, 0, time.UTC)
	memory = f.applyBotMemory(t, memory, channel, "channel-note")
	memory = f.applyBotMemory(t, memory, domain.MemoryAction{
		Action: "save", Content: "上季度旧排班。", ExpiresAt: &expired, ProjectID: f.scope.ProjectID,
	}, "old-shift")
	memory = f.applyBotMemory(t, memory, domain.MemoryAction{
		Action: "approve", CandidateID: proposal.CandidateID, Content: channel.Content,
	}, "approve")
	memory = f.applyBotMemory(t, memory, domain.MemoryAction{
		Action: "save", Content: channel.Content, ProjectID: f.scope.ProjectID,
	}, "project-note")
	memory = f.applyBotMemory(t, memory, domain.MemoryAction{
		Action: "save", Content: "保留去年的会议安排。", ExpiresAt: &expired,
	}, "old-meeting")
	if len(memory.Items) != 7 || memory.Items[4].Source == nil || *memory.Items[4].Source != proposal.MemorySource {
		t.Fatal("整理前的记忆条目或审批来源不符")
	}
	before, err := os.ReadFile(doc.Path)
	if err != nil {
		t.Fatal(err)
	}

	runChatBrowser(t, f.s, os.Getenv("AW_BOT_MEMORY_ORGANIZE_EVIDENCE"), "bot-memory-organize")

	after, err := os.ReadFile(doc.Path)
	if err != nil || string(after) != string(before) {
		t.Errorf("整批撤销后 MEMORY.md 未逐字节恢复，读取错误 %v", err)
	}
	restored := f.readBotMemory(t, bot)
	if restored.Revision == memory.Revision || restored.CanUndo || restored.Conflict || !reflect.DeepEqual(restored.Items, memory.Items) {
		t.Error("整批撤销未恢复原条目、范围、来源或过期状态")
	}
	f.checkProposal(t, proposal, "approved", memory.Items[4].ID)
}
