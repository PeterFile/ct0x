package platform

import (
	"strings"
	"testing"
	"unicode/utf8"

	"agentworkspace/internal/domain"
)

func TestOwnerAnnouncementKeepsDeliveryLimits(t *testing.T) {
	const limit = "仅模拟登录，跨用户共享仍未验证。"
	for _, intro := range []string{"", strings.Repeat("正在检查页面。", 100)} {
		got := ownerAnnouncement("共享看板"+strings.Repeat("需求", 50), intro+"\n"+limit)
		if !strings.Contains(got, "本轮执行（共享看板") || !strings.Contains(got, limit) || len(got) > 240 || !utf8.ValidString(got) || strings.Contains(got, "已完成：") || strings.Contains(got, "完整报告") != (intro != "") {
			t.Fatal(got)
		}
	}
}

func TestOwnerAnnouncementFlattensMarkdownLinksAndAvoidsLocalPaths(t *testing.T) {
	const localPath = "/Volumes/HDD/MyStorage/Projects/agent-workspace/.local/manual-test/index.html"
	cases := []struct {
		name      string
		title     string
		reply     string
		wantText  string
		wantMore  bool
		forbidSub []string
	}{
		{
			name:      "short reply with local markdown link",
			title:     "开发冲浪小游戏",
			reply:     "已完成页面构建，点击 [打开《逐浪日记》](" + localPath + ") 即可试玩。",
			wantText:  "打开《逐浪日记》",
			wantMore:  false,
			forbidSub: []string{"/Volumes/HDD/", "](/", "。…"},
		},
		{
			name:      "long reply truncated with local markdown link",
			title:     "开发冲浪小游戏",
			reply:     strings.Repeat("已实现海浪渲染、计分与触控操作并完成自检。", 12) + " 点击入口体验：[打开《逐浪日记》](" + localPath + ")",
			wantText:  "打开《逐浪日记》",
			wantMore:  true,
			forbidSub: []string{"/Volumes/HDD/", "](/", "。…"},
		},
		{
			name:      "single long sentence with local markdown link",
			title:     "开发冲浪小游戏",
			reply:     "已完成《逐浪日记》冲浪小游戏的全部开发与本地构建，包括动态海浪渲染、键盘与触控操作、障碍物躲避、实时计分与最高分持久化，可直接点击 [打开《逐浪日记》](" + localPath + ") 体验",
			wantText:  "打开《逐浪日记》",
			wantMore:  true,
			forbidSub: []string{"/Volumes/HDD/", "](/", "。…"},
		},
		{
			name:      "inline images and empty labels",
			title:     "导出素材",
			reply:     "已生成 ![封面预览](/Volumes/HDD/assets/cover.png) 与说明，忽略 ![](/Volumes/HDD/assets/blank.png) 和 [](/Volumes/HDD/assets/empty.html)。",
			wantText:  "封面预览",
			wantMore:  false,
			forbidSub: []string{"/Volumes/HDD/", "](", "![", "。…"},
		},
		{
			name:      "nested brackets parens escapes and titles",
			title:     "整理文档",
			reply:     `见 [版本 \[v1\]](/Volumes/HDD/notes (2)/a\)b.html "预览 (beta)")、[![图标](/Volumes/HDD/icon.png)](/Volumes/HDD/home.html) 与 [报告](</Volumes/HDD/My Disk/draft (1.html>)。`,
			wantText:  "版本 [v1]、图标 与 报告",
			wantMore:  false,
			forbidSub: []string{"/Volumes/HDD/", "](", "。…"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ownerAnnouncement(tc.title, tc.reply)
			if len(got) > 240 || !utf8.ValidString(got) {
				t.Fatalf("invalid announcement len=%d valid=%v got=%q", len(got), utf8.ValidString(got), got)
			}
			if !strings.Contains(got, tc.wantText) {
				t.Fatalf("missing readable text %q in %q", tc.wantText, got)
			}
			if strings.Contains(got, "（完整报告见子区）") != tc.wantMore {
				t.Fatalf("unexpected more suffix state want=%v got=%q", tc.wantMore, got)
			}
			for _, bad := range tc.forbidSub {
				if strings.Contains(got, bad) {
					t.Fatalf("unexpected substring %q in %q", bad, got)
				}
			}
		})
	}
}

func TestOwnerAnnouncementTruncatesCleanlyWithoutAwkwardEllipsis(t *testing.T) {
	t.Run("prefers clean Chinese sentence boundary without ellipsis", func(t *testing.T) {
		reply := strings.Repeat("已完成前置配置与构建验证。", 15) + "核心页面与交互均已通过本地回归测试，可直接体验。"
		got := ownerAnnouncement("开发冲浪小游戏", reply)
		if len(got) > 240 || !utf8.ValidString(got) {
			t.Fatalf("invalid len=%d got=%q", len(got), got)
		}
		if strings.Contains(got, "。…") || strings.Contains(got, "：…") {
			t.Fatalf("expected clean sentence boundary without ellipsis, got %q", got)
		}
		if !strings.HasPrefix(got, "负责人已完成本轮执行（开发冲浪小游戏）。") || !strings.HasSuffix(got, "（完整报告见子区）") {
			t.Fatalf("unexpected framing: %q", got)
		}
		if !strings.Contains(got, "核心页面与交互均已通过本地回归测试，可直接体验。") {
			t.Fatalf("missing ending conclusion: %q", got)
		}
	})

	t.Run("keeps short complete trailing sentence cleanly", func(t *testing.T) {
		reply := strings.Repeat("铺垫说明", 60) + "。仅本地验证，跨端尚未测试。"
		got := ownerAnnouncement("开发冲浪小游戏", reply)
		if len(got) > 240 || !utf8.ValidString(got) {
			t.Fatalf("invalid len=%d got=%q", len(got), got)
		}
		want := "负责人已完成本轮执行（开发冲浪小游戏）。仅本地验证，跨端尚未测试。（完整报告见子区）"
		if got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	})

	t.Run("prefers clean English sentence boundary without breaking filenames", func(t *testing.T) {
		reply := strings.Repeat("Checked build pipeline and verified artifacts. ", 8) + "Opened index.html in desktop browser and verified gameplay."
		got := ownerAnnouncement("Surf Game", reply)
		if len(got) > 240 || !utf8.ValidString(got) {
			t.Fatalf("invalid len=%d got=%q", len(got), got)
		}
		if strings.Contains(got, "。…") || strings.Contains(got, "：…") {
			t.Fatalf("expected clean English sentence boundary, got %q", got)
		}
		if !strings.Contains(got, "Opened index.html in desktop browser and verified gameplay.") {
			t.Fatalf("missing complete trailing English sentence: %q", got)
		}
	})

	t.Run("mid-sentence fallback avoids awkward ellipsis and trims leading punctuation", func(t *testing.T) {
		title := "开发冲浪小游戏"
		prefix := "负责人已完成本轮执行（开发冲浪小游戏）。"
		midBudget := 240 - len(strings.TrimSuffix(prefix, "。")+"：…") - len("（完整报告见子区）")
		tail := "支持键盘和触控操作，已通过基础回归验证，可直接打开试玩"
		leadNoise := ")]），：、"
		padLen := midBudget - len(tail) - len(leadNoise) + 60
		reply := strings.Repeat("甲", padLen/3+1) + leadNoise + tail
		got := ownerAnnouncement(title, reply)
		if len(got) > 240 || !utf8.ValidString(got) {
			t.Fatalf("invalid len=%d got=%q", len(got), got)
		}
		if strings.Contains(got, "。…") {
			t.Fatalf("must not contain awkward 。…: %q", got)
		}
		if !strings.HasPrefix(got, "负责人已完成本轮执行（开发冲浪小游戏）：…") || !strings.HasSuffix(got, "（完整报告见子区）") {
			t.Fatalf("expected ：… mid-sentence prefix, got %q", got)
		}
		gotTail := strings.TrimSuffix(strings.TrimPrefix(got, "负责人已完成本轮执行（开发冲浪小游戏）：…"), "（完整报告见子区）")
		if strings.HasPrefix(gotTail, "，") || strings.HasPrefix(gotTail, "。") || strings.HasPrefix(gotTail, "：") || strings.HasPrefix(gotTail, "、") || strings.HasPrefix(gotTail, ")") || strings.HasPrefix(gotTail, "]") || strings.HasPrefix(gotTail, " ") {
			t.Fatalf("leading punctuation not trimmed: %q", got)
		}
		if !strings.Contains(got, tail) {
			t.Fatalf("missing trailing content: %q", got)
		}
	})

	t.Run("mid-sentence fallback strips closing brackets at cut boundary", func(t *testing.T) {
		title := "开发冲浪小游戏"
		midPrefix := "负责人已完成本轮执行（开发冲浪小游戏）：…"
		midBudget := 240 - len(midPrefix) - len("（完整报告见子区）")
		tail := strings.Repeat("试", (midBudget-6)/3)
		reply := strings.Repeat("前", 40) + ")]）" + tail
		got := ownerAnnouncement(title, reply)
		if len(got) > 240 || !utf8.ValidString(got) {
			t.Fatalf("invalid len=%d got=%q", len(got), got)
		}
		if !strings.HasPrefix(got, midPrefix+tail) {
			t.Fatalf("expected leading brackets trimmed before tail, got %q", got)
		}
	})

	t.Run("mid-sentence English fallback avoids cutting inside ASCII word", func(t *testing.T) {
		reply := "completed comprehensive verification of the entire rendering pipeline and implementation details across keyboard controls touch gestures responsive layout audio effects and local score persistence without regressions"
		got := ownerAnnouncement("Surf Game", reply)
		if len(got) > 240 || !utf8.ValidString(got) {
			t.Fatalf("invalid len=%d got=%q", len(got), got)
		}
		if strings.Contains(got, "。…") {
			t.Fatalf("must not contain awkward 。…: %q", got)
		}
		prefix := "负责人已完成本轮执行（Surf Game）：…"
		if !strings.HasPrefix(got, prefix) {
			t.Fatalf("expected mid-sentence prefix %q in %q", prefix, got)
		}
		tail := strings.TrimSuffix(strings.TrimPrefix(got, prefix), "（完整报告见子区）")
		idx := strings.Index(reply, tail)
		if idx <= 0 || reply[idx-1] != ' ' {
			t.Fatalf("expected word boundary snap in English mid-sentence fallback, tail=%q got=%q", tail, got)
		}
	})

	t.Run("exact budget fit after sentence boundary keeps full sentence", func(t *testing.T) {
		title := "开发冲浪小游戏"
		prefix := "负责人已完成本轮执行（开发冲浪小游戏）。"
		budget := 240 - len(prefix) - len("（完整报告见子区）")
		sentence := strings.Repeat("测", budget/3-1) + "。"
		reply := strings.Repeat("前文已完成。", 20) + sentence
		got := ownerAnnouncement(title, reply)
		want := prefix + sentence + "（完整报告见子区）"
		if got != want {
			t.Fatalf("got %q (len=%d), want %q (len=%d)", got, len(got), want, len(want))
		}
	})

	t.Run("sweep lengths never leak paths or produce awkward ellipsis", func(t *testing.T) {
		for n := 1; n <= 40; n++ {
			reply := strings.Repeat("步骤完成，", n) + "…点击 [打开《逐浪日记》](/Volumes/HDD/a/b/index.html) 试玩。"
			got := ownerAnnouncement("开发冲浪小游戏", reply)
			if len(got) > 240 || !utf8.ValidString(got) {
				t.Fatalf("n=%d invalid len=%d got=%q", n, len(got), got)
			}
			if strings.Contains(got, "。…") || strings.Contains(got, "/Volumes/HDD/") || strings.Contains(got, "](") {
				t.Fatalf("n=%d invalid output: %q", n, got)
			}
		}
	})
}

func TestDisplayOwnerAnnouncementRepairsLegacyLinks(t *testing.T) {
	const prefix = "负责人已完成本轮执行（示例）。"
	const more = "（完整报告见子区）"
	const broken = prefix + "…打开预览](/private/example (1)/index.html)。" + more
	message := domain.Message{TaskID: "task", SourceKind: domain.SourceMember, Content: broken}
	for _, tc := range []struct{ raw, want string }{
		{broken, prefix + "打开预览。" + more},
		{prefix + "[说明](/a/b.md)", prefix + "说明"},
		{prefix + "验收通过。", prefix + "验收通过。"},
		{"正文 [路径](/a/b.md)", "正文 [路径](/a/b.md)"},
	} {
		m := message
		m.Content = tc.raw
		displayOwnerAnnouncement(&m)
		if m.Content != tc.want {
			t.Fatalf("displayed %q, want %q", m.Content, tc.want)
		}
	}
	user, subarea, chat := message, message, message
	user.SourceKind, subarea.SubareaID, chat.TaskID = domain.SourceUser, "task", ""
	for _, m := range []domain.Message{user, subarea, chat} {
		displayOwnerAnnouncement(&m)
		if m.Content != broken {
			t.Fatal("普通正文被改写")
		}
	}
}
