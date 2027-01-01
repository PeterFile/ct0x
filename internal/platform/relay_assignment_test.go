package platform

import (
	"errors"
	"fmt"
	"slices"
	"testing"

	"agentworkspace/internal/domain"
)

func TestRelayAssignments(t *testing.T) {
	roster := []domain.BotRosterEntry{
		{ID: "owner", Name: "总管", Role: "负责拉数据与整理数据", Primary: true, Self: true},
		{ID: "data", Name: "数据专员", Role: "负责拉数据与整理数据"},
		{ID: "author", Name: "文案同事", Role: "撰写文案和草稿"},
		{ID: "editor", Name: "校对员", Role: "负责审校和校对"},
		{ID: "research", Name: "调研员", Role: "市场调研"},
		{ID: "schedule", Name: "活动专员", Role: "活动日程"},
		{ID: "round", Name: "小圆", Role: "核对预算与表格"},
		{ID: "wang", Name: "小王", Role: "图表"},
	}
	for _, test := range []struct {
		text string
		want []domain.RelayTask
	}{
		{"按职责分工，拉数据 → 写草稿 → 审校", []domain.RelayTask{
			{RecipientID: "data", RecipientName: "数据专员", PublicRole: "负责拉数据与整理数据", Content: "拉数据", Output: "data.csv"},
			{RecipientID: "author", RecipientName: "文案同事", PublicRole: "撰写文案和草稿", Content: "写草稿", Input: "data.csv", Output: "draft.md"},
			{RecipientID: "editor", RecipientName: "校对员", PublicRole: "负责审校和校对", Content: "审校", Input: "draft.md", Output: "review.md"},
		}},
		{"按职责分工，把本次产品发布的市场调研交给合适的 Bot 做，再请文案同事整理成一页", []domain.RelayTask{
			{RecipientID: "research", RecipientName: "调研员", PublicRole: "市场调研", Content: "把本次产品发布的市场调研交给合适的 Bot 做", Output: "research.md"},
			{RecipientID: "author", RecipientName: "文案同事", PublicRole: "撰写文案和草稿", Content: "整理成一页", Input: "research.md", Output: "summary.md"},
		}},
		{"在共享工作区写入本次活动的日程文件，交给校对员审校", []domain.RelayTask{
			{RecipientID: "schedule", RecipientName: "活动专员", PublicRole: "活动日程", Content: "在共享工作区写入本次活动的日程文件", Output: "schedule.md"},
			{RecipientID: "editor", RecipientName: "校对员", PublicRole: "负责审校和校对", Content: "审校", Input: "schedule.md", Output: "review.md"},
		}},
		{"按职责分工，请小圆核对预算与表格", []domain.RelayTask{
			{RecipientID: "round", RecipientName: "小圆", PublicRole: "核对预算与表格", Content: "核对预算与表格"},
		}},
		{"发给小圆：查数据，再交给小王：写稿", []domain.RelayTask{
			{RecipientID: "round", RecipientName: "小圆", PublicRole: "核对预算与表格", Content: "查数据", Output: "data.csv"},
			{RecipientID: "wang", RecipientName: "小王", PublicRole: "图表", Content: "写稿", Input: "data.csv", Output: "draft.md"},
		}},
	} {
		t.Run(test.text, func(t *testing.T) {
			tasks, handled, err := relayAssignments(test.text, roster)
			if !handled || err != nil || !slices.Equal(tasks, test.want) {
				t.Fatalf("plan = %+v, handled = %v, error = %v", tasks, handled, err)
			}
		})
	}
}

func TestRelayAssignmentsOnePlan(t *testing.T) {
	roster := make([]domain.BotRosterEntry, 80)
	for i := range roster {
		name := fmt.Sprintf("bot%d", i)
		roster[i] = domain.BotRosterEntry{ID: domain.ID(name), Name: name, Role: "登记借阅"}
	}
	roster[1] = domain.BotRosterEntry{ID: "a", Name: "陈安", Role: "撰写展签，设计藏品封套"}
	roster[73] = domain.BotRosterEntry{ID: "b", Name: "杜帆", Role: "撰写展签"}
	for range 2 {
		tasks, handled, err := relayAssignments("按职责分工，撰写展签 → 设计藏品封套。", roster)
		if !handled || err != nil || len(tasks) != 2 || tasks[0].RecipientID != "b" || tasks[1].RecipientID != "a" ||
			tasks[0].Content != "撰写展签" || tasks[1].Content != "设计藏品封套" ||
			tasks[0].Output != "step-1.md" || tasks[1].Input != "step-1.md" || tasks[1].Output != "step-2.md" {
			t.Fatalf("plan = %+v, handled = %v, error = %v", tasks, handled, err)
		}
		if tasks, handled, err := relayAssignments("按职责分工，撰写展签", roster); !handled || !errors.Is(err, domain.Invalid) || len(tasks) != 0 {
			t.Fatalf("ambiguous plan = %+v, handled = %v, error = %v", tasks, handled, err)
		}
		slices.Reverse(roster)
	}
}

func TestRelayAssignmentsClaimAmbiguity(t *testing.T) {
	roster := []domain.BotRosterEntry{
		{ID: "owner", Name: "总管", Self: true, Primary: true},
		{ID: "a", Name: "小圆", Role: "核对表格"},
		{ID: "b", Name: "小王", Role: "撰写文案和草稿"},
		{ID: "c", Name: "小夏", Role: "撰写文案和草稿"},
		{ID: "d", Name: "小夏", Role: "设计网页"},
		{ID: "e", Name: "Ana", Role: "Plan meetings"},
		{ID: "f", Name: "Jo", Role: "administer benefits"},
		{ID: "g", Name: "林嘉", Role: "录音设备维护"},
		{ID: "h", Name: "小王：整理", Role: "归档"},
	}
	for _, text := range []string{
		"按职责分工，核对表格 → 写草稿",
		"按职责分工，核对表格 → 设计海报 → 写草稿",
		"按职责分工，请小圆助理核对表格",
		"按职责分工，请林嘉平先把录音设备修好",
		"按职责分工，把录音设备的采购合同翻成日文",
		"发给小圆：查数据，再交给小夏：写稿",
		"发给小圆发消息：查数据，再交给小王：写稿",
		"发给小圆：查数据，再交给小王：整理清单",
		"发给小圆：查数据，再交给小王：写稿（暂缓联系）",
		"发给小圆：查数据，再交给小王",
		"发给小圆：查数据，再交给：写稿",
		"发给小圆：查数据，再交给总管：写稿",
		"发给小圆：查数据，再交给小圆：写稿",
		"发给小圆：查数据，再交给小冬：写稿",
		"发给小圆：查数据，等我确认后再交给小王：写稿",
		"发给小圆：查数据，不要交给小王：写稿",
		"发给小圆：查数据，“再交给小王：写稿”",
		"按职责分工，核对表格 → 私聊内容",
		"按职责分工，核对表格 → ",
		"按职责分工，核对表格 → 写草稿 → 设计网页 → 录音设备维护 → Print notes",
		"Ask Joana to plan meetings, then ask Jo to print notes.",
		"Have Joana review benefits, then ask Ana to plan meetings.",
	} {
		t.Run(text, func(t *testing.T) {
			tasks, handled, err := relayAssignments(text, roster)
			if !handled || !errors.Is(err, domain.Invalid) || len(tasks) != 0 {
				t.Fatalf("plan = %+v, handled = %v, error = %v", tasks, handled, err)
			}
		})
	}
	if tasks, handled, err := relayAssignments("发给小圆：查数据，再交给小王：写稿", nil); !handled || len(tasks) != 0 || !errors.Is(err, domain.Invalid) {
		t.Fatalf("empty roster = %+v, handled = %v, error = %v", tasks, handled, err)
	}
}

func TestRelayAssignmentsUnrelated(t *testing.T) {
	for _, text := range []string{
		"能找到负责核对表格的同事吗？",
		"写入本次活动的日程文件",
		"创建两个 Bot，分别负责市场和文案",
		"每周五交给小王：复查表格",
		"发给小圆：核对小王的旧稿",
		"发给小圆：先拉数据，再核对小王的收据",
		"发给小圆：请参考 @小王 的提示：表头日期在第三栏",
		"@小圆：把 2025 → 2026 放在表头，核对小王的旧表",
		"@Yuan: Review Ann Smith's notes",
	} {
		tasks, handled, err := relayAssignments(text, nil)
		if handled || err != nil || len(tasks) != 0 {
			t.Errorf("%s returned %+v, %v, %v", text, tasks, handled, err)
		}
	}
}

func TestRelayAssignmentOutputCollisions(t *testing.T) {
	people := []domain.BotRosterEntry{{ID: "a", Name: "小圆"}, {ID: "b", Name: "小王"}, {ID: "c", Name: "小林"}, {ID: "d", Name: "小赵"}}
	for _, tc := range []struct {
		request string
		files   []string
	}{
		{"小圆：拉数据 → 小王：用数据写报告", []string{"data.csv", "step-2.md"}},
		{"小圆：拉数据 → 小王：写稿 → 小林：核对数据", []string{"data.csv", "draft.md", "step-3.csv"}},
		{"小圆：写草稿 → 小王：审校 → 小林：修改草稿", []string{"draft.md", "review.md", "step-3.md"}},
		{"小圆：拉数据 → 小王：整理数据 → 小林：用数据写报告 → 小赵：汇总数据", []string{"data.csv", "step-2.csv", "step-3.md", "step-4.csv"}},
		{"小圆：拉数据 → 小王：读取 data.csv 后写摘要", []string{"data.csv", "summary.md"}},
	} {
		tasks, handled, err := relayAssignments("按职责分工，"+tc.request, people)
		if !handled || err != nil || len(tasks) != len(tc.files) {
			t.Fatalf("%s: %+v, %v, %v", tc.request, tasks, handled, err)
		}
		input := ""
		for i, task := range tasks {
			if task.RecipientID != people[i].ID || task.Input != input || task.Output != tc.files[i] {
				t.Errorf("%s, step %d: %+v", tc.request, i+1, task)
			}
			input = tc.files[i]
		}
	}
	for _, request := range []string{
		"小王：用数据覆盖原文件",
		"小王：原地修改输入文件",
		"小王：用数据写回 data.csv",
		"小王：把数据保存为 data.csv",
		"小王：整理数据 → 小林：写入 data.csv",
		"小王：Overwrite data.csv",
	} {
		tasks, handled, err := relayAssignments("按职责分工，小圆：拉数据 → "+request, people)
		if !handled || !errors.Is(err, domain.Invalid) || len(tasks) != 0 {
			t.Errorf("%s: %+v, %v, %v", request, tasks, handled, err)
		}
	}
}
