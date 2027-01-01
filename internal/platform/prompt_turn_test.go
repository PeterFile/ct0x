package platform_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"unicode"

	"agentworkspace/internal/domain"
)

type promptTurn struct {
	Coordination    bool                 `json:"coordination,omitempty"`
	CanForward      bool                 `json:"can_forward,omitempty"`
	ReplyOnly       bool                 `json:"reply_only,omitempty"`
	View            string               `json:"view,omitempty"`
	Pending         []domain.Message     `json:"pending"`
	ReferenceRoots  map[domain.ID]string `json:"reference_roots"`
	Instructions    string               `json:"turn_instructions"`
	ProposalHeading string               `json:"proposal_heading"`
	CanAsk          bool                 `json:"can_ask"`
	ReplyAs         string               `json:"reply_as"`
	AvailableTools  []domain.ToolName    `json:"available_tools"`
	AfterSequence   int64                `json:"after_sequence"`
}

func readTurn(t *testing.T, req domain.RunRequest) promptTurn {
	t.Helper()
	var turn promptTurn
	if err := json.Unmarshal([]byte(req.Prompt), &turn); err != nil {
		t.Errorf("无法读取本轮上下文 %v", err)
	}
	return turn
}

func TestPromptKeepsSystemAcrossChatTurns(t *testing.T) {
	f := newFixture(t)
	lead := f.member(t, "接话人", domain.Permanent)
	f.member(t, "同事", domain.Permanent)
	setChatDefault(t, f, lead.ID, "choose")
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	var first domain.RunRequest
	for i, tc := range []struct {
		text                       string
		explicit, discussion, hold bool
	}{
		{text: "怎么称呼你？"},
		{text: "你的职责是什么？"},
		{text: "给我一点建议", explicit: true},
		{text: "你们讨论一下当前项目的技术栈", discussion: true},
		{text: "看看配置怎么改，暂不动文件", hold: true},
		{text: "接着说说你的建议"},
	} {
		input := domain.MessageInput{Content: tc.text}
		if tc.explicit {
			input.RecipientMemberIDs = []domain.ID{lead.ID}
		}
		msg := f.message(t, input, key(tc.text)).Message
		req := nextRun(t, f.p)
		waitForContextRun(t, f, f.scope, lead.ID, msg.ID)
		turn := readTurn(t, req)
		if i == 0 {
			first = req
		} else if req.SystemPrompt != first.SystemPrompt || req.PromptCacheKey != first.PromptCacheKey || req.SessionID != first.SessionID ||
			req.NativeSessionID != "native" || turn.AfterSequence == 0 || req.SingleUse {
			t.Errorf("第 %d 轮未沿用相同系统提示、会话和缓存键", i+1)
		}
		if !strings.Contains(req.SystemPrompt, "turn_instructions") || strings.IndexFunc(req.SystemPrompt+turn.Instructions, func(r rune) bool { return unicode.Is(unicode.Han, r) }) >= 0 {
			t.Errorf("第 %d 轮未以英文说明本轮指引", i+1)
		}
		if turn.ProposalHeading != "## 方案" || !turn.CanAsk || req.OpenQuestion == nil || !strings.Contains(req.Prompt, tc.text) {
			t.Errorf("第 %d 轮丢失方案标题、提问能力或用户原话", i+1)
		}
		if turn.CanForward != (!tc.explicit && !tc.discussion) || turn.Coordination == tc.discussion || turn.ReplyOnly != tc.hold ||
			strings.Contains(turn.Instructions, "<opinion>") != tc.discussion ||
			slices.Contains(turn.AvailableTools, domain.ToolCreateTask) == tc.discussion {
			t.Errorf("第 %d 轮未根据本轮输入刷新转交、发言、暂缓和工具名单", i+1)
		}
	}
}

func TestPromptLongTurnWithDefaultResponder(t *testing.T) {
	synctest.Test(t, testPromptLongTurnWithDefaultResponder)
}

func testPromptLongTurnWithDefaultResponder(t *testing.T) {
	f := newFixture(t)
	lead := f.member(t, "小林", domain.Permanent)
	f.member(t, "小张", domain.Permanent)
	setChatDefault(t, f, lead.ID, "choose")
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	var first domain.RunRequest
	for i, letter := range []string{"x", "y"} {
		body := strings.Repeat(letter, 63<<10)
		msg := f.message(t, domain.MessageInput{Content: body}, key(letter)).Message
		routed := routeMessage(t, f, msg.ID, domain.MessageRouteResolved)
		if !slices.Equal(routed.Route.RecipientMemberIDs, []domain.ID{lead.ID}) {
			t.Fatal("长输入未路由给默认接话人")
		}
		req := nextRun(t, f.p)
		waitForContextRun(t, f, f.scope, lead.ID, msg.ID)
		turn := readTurn(t, req)
		if len(req.Prompt) > 64<<10 || len(turn.Pending) != 1 || turn.Pending[0].Content != body || turn.Pending[0].ID != msg.ID {
			t.Fatalf("第 %d 轮原话未完整投递，输入包 %d 字节", i+1, len(req.Prompt))
		}
		if !turn.CanAsk || !turn.Coordination || !turn.CanForward || turn.ReplyOnly || turn.Instructions != "" ||
			!slices.Contains(turn.AvailableTools, domain.ToolSendMessage) || !slices.Contains(turn.AvailableTools, domain.ToolCreateTask) {
			t.Fatal("接话人丢失本轮的提问、消息或派工权限")
		}
		if i == 0 {
			first = req
		} else if turn.AfterSequence == 0 || req.NativeSessionID == "" || req.SessionID != first.SessionID || req.SystemPrompt != first.SystemPrompt || req.PromptCacheKey != first.PromptCacheKey {
			t.Fatal("长输入未在原会话续接")
		}
		t.Logf("turn=%d bytes=%d body=%d after=%d tools=%d", i+1, len(req.Prompt), len(body), turn.AfterSequence, len(turn.AvailableTools))
	}
}
