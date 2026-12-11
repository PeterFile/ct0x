package platform_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

func TestChannelRouteFallbackContextIsBoundedAndScoped(t *testing.T) {
	snapshot := make(chan string, 16)
	f, _ := routedFixture(t, testMessageRouter(func(ctx context.Context, req routeproposal.Request) (routeproposal.Proposal, error) {
		snapshot <- req.Prompt()
		return fixtureDiscussion(ctx, req)
	}))
	member := f.member(t, "接话成员", domain.Permanent)
	other := f
	other.scope = f.fixtureChannel(t, "另群", "separate route context")
	other.message(t, domain.MessageInput{Content: "其他频道私有材料。"}, key("other context"))
	for i, text := range []string{"太早的信息。", "CSV 升级记录。", "保留空导出表头。", "只核对第一行。", "旧版继续兼容。", "复现完成。"} {
		f.message(t, domain.MessageInput{Content: text, RecipientMemberIDs: []domain.ID{member.ID}}, key("context-"+string(rune('1'+i))))
	}
	target := f.message(t, domain.MessageInput{Content: "请看列顺序。"}, key("context-bound fallback"))
	if _, err := f.s.ReprobeProviders(f.ctx); err != nil {
		t.Fatal(err)
	}
	if err := f.s.AdvanceMessageRouteForTest(f.ctx, f.scope, target.Message.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case prompt := <-snapshot:
		var in struct {
			Recent []struct{ Text string } `json:"recent_context"`
		}
		if err := json.Unmarshal([]byte(prompt), &in); err != nil {
			t.Fatal(err)
		}
		if len(in.Recent) != 5 || strings.Contains(prompt, "太早的信息") || strings.Contains(prompt, "其他频道私有材料") ||
			!strings.Contains(prompt, "保留空导出表头") || !strings.Contains(prompt, "请看列顺序") {
			t.Fatalf("fallback context not scoped or bounded: %s", prompt)
		}
	default:
		t.Fatal("fallback did not invoke its model")
	}
}
