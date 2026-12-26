package platform

import (
	"errors"
	"slices"
	"testing"

	"agentworkspace/internal/domain"
)

type unavailableOrganizationReader struct{ domain.Reader }

func (unavailableOrganizationReader) Project(domain.ID) (domain.Project, error) {
	return domain.Project{}, domain.Unavailable
}

func (unavailableOrganizationReader) MemoryCandidate(domain.ID, domain.ID) (domain.MemoryCandidate, error) {
	return domain.MemoryCandidate{}, domain.Unavailable
}

func TestBotMemoryOrganizeOnlyChecksRelevantSources(t *testing.T) {
	r := unavailableOrganizationReader{}
	m := domain.BotMemory{BotID: "bot", Items: []domain.MemoryItem{
		{ID: "a", Content: "已批准", Source: &domain.MemorySource{CandidateID: "source"}},
		{ID: "b", Content: "项目内", ProjectID: "project"},
		{ID: "c", Content: "项目内", ProjectID: "another"},
		{ID: "d", Content: "已批准", Issue: "conflict"},
		{ID: "e", Content: "已批准", Revoked: true},
	}}
	if got, err := memoryOrganization(r, m); err != nil || len(got) != 0 {
		t.Fatalf("无整理建议时读取了无关来源 %+v %v", got, err)
	}
	m.Items = append(m.Items, domain.MemoryItem{ID: "first", Content: "欢迎"}, domain.MemoryItem{ID: "second", Content: "欢迎"})
	want := []domain.MemorySuggestion{{ID: "second", Reason: "duplicate", KeepID: "first"}}
	if got, err := memoryOrganization(r, m); err != nil || !slices.Equal(got, want) {
		t.Fatalf("无关来源影响了有效建议 %+v %v", got, err)
	}
	for i := range 2 {
		m.Items[i].Issue = "expired"
		if _, err := memoryOrganization(r, m); !errors.Is(err, domain.Unavailable) {
			t.Fatalf("未核对所选项的范围或来源 %v", err)
		}
		m.Items[i].Issue = ""
	}
}

func TestBotMemoryOrganizePreservesParagraphBoundaries(t *testing.T) {
	const block = "<!--aw:m 0123456789abcdef0123456789abcdef-->\n旧资料\n<!--aw:/m 0123456789abcdef0123456789abcdef-->"
	for _, c := range []struct{ before, after, gap string }{
		{"\n\n", "\n\n", "\n\n"},
		{"\r\n\r\n", "\r\n\r\n", "\r\n\r\n"},
		{"\r\n \r\n", "\n\n", "\r\n \r\n\n\n"},
		{"\n\n", "\n", "\n\n\n"},
		{"\n", "\n", "\n\n"},
		{"\n\r\n", "\n\n", "\n\r\n\n\n"},
	} {
		doc := domain.BotDocument{Content: "标题  " + c.before + block + c.after + "正文\r\n"}
		entries, ok := parseMemory(doc.Content)
		if !ok || len(entries) != 3 {
			t.Fatal("未能识别测试段落")
		}
		entries[1].ID = entries[1].Marker
		remove := &domain.MemoryOrganization{Selections: []domain.MemorySuggestion{{ID: entries[1].ID, Reason: "expired"}}}
		content, next := organizedMemory(doc, domain.MemoryIndex{Entries: entries}, remove)
		parsed, ok := parseMemory(content)
		if !ok || content != "标题  "+c.gap+"正文\r\n" || len(parsed) != 2 || !slices.Equal(parsed, next.Entries) {
			t.Fatalf("整理后段落与文件边界不符 %q", content)
		}
	}
}
