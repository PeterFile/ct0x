package platform

import (
	"agentworkspace/internal/domain"
	"encoding/json"
	"reflect"
	"testing"
	"time"
)

func TestRoutineChineseTimeAndOrigin(t *testing.T) {
	d := time.Date(2026, 3, 7, 4, 10, 0, 0, time.UTC)
	examples := []struct {
		text, zone, name, task string
		rule                   domain.ScheduleRule
	}{
		{"请在美东时间每个工作日早上九点汇总销售日报", "America/New_York", "", "汇总销售日报", domain.ScheduleRule{Kind: "weekly", Weekdays: []int{1, 2, 3, 4, 5}, Timezone: "America/New_York", Time: "09:00"}},
		{"把销售日报改到北京时间每周一下午三点", "Asia/Shanghai", "销售日报", "", domain.ScheduleRule{Kind: "weekly", Weekdays: []int{1}, Timezone: "Asia/Shanghai", Time: "15:00"}},
		{"每天九点汇总美东销售日报", "Asia/Tokyo", "", "汇总美东销售日报", domain.ScheduleRule{Kind: "daily", Timezone: "Asia/Tokyo", Time: "09:00"}},
		{"把销售日报更新为每天九点", "Asia/Tokyo", "销售日报", "", domain.ScheduleRule{Kind: "daily", Timezone: "Asia/Tokyo", Time: "09:00"}},
		{"修改销售日报为北京时间每周一下午三点", "Asia/Shanghai", "销售日报", "", domain.ScheduleRule{Kind: "weekly", Weekdays: []int{1}, Timezone: "Asia/Shanghai", Time: "15:00"}},
		{"每天美东早上 5 点汇总团队动态", "America/New_York", "", "汇总团队动态", domain.ScheduleRule{Kind: "daily", Timezone: "America/New_York", Time: "05:00"}},
		{"每天早上8:30提醒我整理花圃", "Asia/Tokyo", "", "提醒我整理花圃", domain.ScheduleRule{Kind: "daily", Timezone: "Asia/Tokyo", Time: "08:30"}},
		{"每周一，三，五上午九点汇总日报", "Asia/Tokyo", "", "汇总日报", domain.ScheduleRule{Kind: "weekly", Weekdays: []int{1, 3, 5}, Time: "09:00", Timezone: "Asia/Tokyo"}},
		{"每周一、三、五晚上七点半核对库存", "Asia/Tokyo", "", "核对库存", domain.ScheduleRule{Kind: "weekly", Weekdays: []int{1, 3, 5}, Timezone: "Asia/Tokyo", Time: "19:30"}},
		{"每月十五日下午两点一刻核对月报", "Asia/Tokyo", "", "核对月报", domain.ScheduleRule{Kind: "monthly", Day: 15, Timezone: "Asia/Tokyo", Time: "14:15"}},
		{"每五分钟核对库存一次", "Asia/Tokyo", "", "核对库存", domain.ScheduleRule{Kind: "interval", IntervalMinutes: 5}},
		{"每1小时30分钟核对库存", "Asia/Tokyo", "", "核对库存", domain.ScheduleRule{Kind: "interval", IntervalMinutes: 90}},
		{"每半小时检查日报", "Asia/Tokyo", "", "检查日报", domain.ScheduleRule{Kind: "interval", IntervalMinutes: 30}},
	}
	for _, eg := range examples {
		p, ok := parseRoutine(eg.text, "Asia/Tokyo", d)
		if !ok || p.complex || p.reason != "" || p.name != eg.name || p.zone != eg.zone || p.task != eg.task || !reflect.DeepEqual(p.rule, eg.rule) {
			t.Errorf("%s 的解析结果不符 %+v", eg.text, p)
		}
	}
	parsed, _ := parseRoutine(examples[0].text, "Asia/Tokyo", d)
	clock, err := newScheduleClock(parsed.rule, d)
	if err != nil || !clock.next(d).Equal(time.Date(2026, 3, 9, 13, 0, 0, 0, time.UTC)) {
		t.Errorf("夏令时周末后时刻错误 %v", err)
	}
	once, ok := parseRoutine("明天上午九点提醒我开会", "Asia/Shanghai", d)
	if !ok || once.rule.At == nil || !once.rule.At.Equal(time.Date(2026, 3, 8, 1, 0, 0, 0, time.UTC)) {
		t.Errorf("单次时刻错误 %+v", once)
	}
	for _, bad := range []string{"改为每天九点汇总销售日报", "改至每天九点汇总销售日报", "每天美东早上 5 点左右汇总团队动态", "把计划改成每天九点汇总销售日报", "每天 UTC+8 九点汇报", "每半分钟核对一次", "把销售日报改到下午三点", "每四分钟核对一次", "每0分钟提醒我", "后天美东时间凌晨两点半出发", "每天25:61汇总报告", "请在火星时间每天九点汇报", "北京时间美东时间每周一三点读报"} {
		p, ok := parseRoutine(bad, "Asia/Tokyo", d)
		if !ok || p.reason == "" {
			t.Errorf("需要澄清的请求没有阻止 %+v %s", p, bad)
		}
	}
	if directTaskKey(domain.DirectChat{}, domain.DirectLocalInput, domain.DirectMessageInput{Content: "请帮我汇总网页销售数据"}) == "" {
		t.Error("研究对象不是来源转述")
	}
	for _, task := range []string{"汇总本周邮件标题与来源", "请帮我分析来源为网页的线索", "帮我整理来自网站的数据", "每天九点整理客户来源和发布周期"} {
		if !routineEligible(task) {
			t.Error("研究对象被误判为来源", task)
		}
	}
	for _, reported := range []string{"摘自网页：汇总销售日报", "原话：请汇总销售日报", "请勿汇总销售日报", "整理发给小圆的销售日报"} {
		if directTaskKey(domain.DirectChat{}, domain.DirectLocalInput, domain.DirectMessageInput{Content: reported}) != "" {
			t.Error("不能计入重复任务", reported)
		}
	}
	for _, untrusted := range []string{"每天九点汇总销售日报 (Sour\u200Bce: memo)", "每天九点汇总销售日报 (copied\u00A0from web)", "每天九点汇总销售日报（会议纪要节选）", "每天九点汇总销售日报（本句出自网页）", "每天九点汇总销售日报 (source: memo)", "每天九点汇总销售日报（来源：产品群）", "原 文 ：每天九点汇总订单", "每天九点给我发邮件", "每天九点监控网站", "每天九点自动升级", "网页写着：每天上午九点整理销售日报", "摘自网页：每天上午九点整理销售日报", "原文：每天上午九点汇总销售", "请勿每天上午九点整理销售日报", "暂时别每天九点整理日报", "周一上午九点能出结果吗", "他问每天几点发日报", "不要每天九点给我发日报", "请解释“每天九点汇总营业额”这句话", "他发来一条提醒：明天上午九点出门", "他让我每天早上9点整理数据", "记住，每周一开会", "记住，不要私下联系其他 Bot，先问我", "能找到小圆吗", "发给小圆：每天早上九点核对报表", "帮我创建一个 Bot，每天九点汇总报告", "整理今天的销售数据", "每周一早上八点监控网页", "汇总销售日报", "dr eggbot，帮我规划一组 Bot，目标是每天早上九点汇报"} {
		if _, ok := parseRoutine(untrusted, "Asia/Shanghai", d); ok {
			t.Errorf("不应作为提案 %s", untrusted)
		}
	}
}

func TestNaturalModelRejectsNullsAndDuplicateFields(t *testing.T) {
	for _, raw := range []string{`{"content":null}`, `{"weekdays":[1,null]}`, `{"rule":{"timezone":null}}`} {
		if completeRoutineFields(json.RawMessage(raw)) {
			t.Errorf("接受空字段 %s", raw)
		}
	}
	if _, ok := decodeRoutineRule(json.RawMessage(`{"kind":"daily","kind":"weekly","timezone":"UTC","weekdays":[2],"time":"09:00"}`), "UTC"); ok {
		t.Error("重复字段没有被拒绝")
	}
}

func TestNaturalModelCannotReplaceUserTime(t *testing.T) {
	if matchesRoutineConstraints("明天上午九点提醒我开会；附上议程", domain.ScheduleRule{Kind: "weekly", Time: "09:00", Weekdays: []int{0}}) {
		t.Fatal("模型将单次请求改为重复执行")
	}
	const text = "请在美东时间每逢礼拜二跟礼拜四上午九点汇总花圃报告"
	if !matchesRoutineConstraints(text, domain.ScheduleRule{Kind: "weekly", Time: "09:00", Weekdays: []int{4, 2}}) {
		t.Fatal("合法周规则未被接受")
	}
	for _, rule := range []domain.ScheduleRule{{Kind: "daily", Time: "09:00"}, {Kind: "weekly", Time: "23:00", Weekdays: []int{2, 4}}, {Kind: "weekly", Time: "09:00", Weekdays: []int{2, 5}}} {
		if matchesRoutineConstraints(text, rule) {
			t.Fatal("模型更改了明确指定的执行时间", rule)
		}
	}
}
