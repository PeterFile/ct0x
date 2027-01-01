package usage_test

import (
	"slices"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/usage"
)

func summaryReport(t *testing.T, q domain.UsageQuery, sources domain.UsageSummarySources, receipts ...domain.UsageReceipt) domain.UsageReport {
	t.Helper()
	ledger, err := usage.NewLedger(q)
	if err != nil {
		t.Fatal(err)
	}
	ledger.SetSummarySources(sources)
	for _, r := range receipts {
		ledger.Record(r)
	}
	report := ledger.Report()
	if report.Items != nil || report.NextCursor != "" || len(report.Rankings) != 2 {
		t.Fatalf("unexpected details %+v", report)
	}
	return report
}

func TestSummaryCalendar(t *testing.T) {
	for _, test := range []struct {
		zone, from, to string
		before, after  string
	}{
		{"Asia/Shanghai", "2024-02-29", "2024-03-02", "2024-02-28T16:00:00Z", "2024-03-02T16:00:00Z"},
		{"America/New_York", "2024-03-09", "2024-03-11", "2024-03-09T05:00:00Z", "2024-03-12T04:00:00Z"},
		{"America/New_York", "2024-11-02", "2024-11-04", "2024-11-02T04:00:00Z", "2024-11-05T05:00:00Z"},
	} {
		zone, err := time.LoadLocation(test.zone)
		if err != nil {
			t.Fatal(err)
		}
		from, _ := time.ParseInLocation(time.DateOnly, test.from, zone)
		to, _ := time.ParseInLocation(time.DateOnly, test.to, zone)
		first, _ := time.Parse(time.RFC3339, test.before)
		after, _ := time.Parse(time.RFC3339, test.after)
		q := domain.UsageQuery{Summary: domain.UsageByModel, From: from, To: to, Location: zone}
		var r domain.UsageReceipt
		for i, at := range []time.Time{first.Add(-time.Nanosecond), first, after.Add(-time.Nanosecond), after} {
			r.Calls = append(r.Calls, domain.UsageCall{Time: at, UsageTokens: domain.UsageTokens{Input: int64(i + 1)}})
		}
		report := summaryReport(t, q, domain.UsageSummarySources{}, r)
		if report.Totals.Input != 5 || len(report.Days) != 3 || report.Days[0].Date != test.from || report.Days[0].Input != 2 ||
			report.Days[1].Input != 0 || report.Days[2].Date != test.to || report.Days[2].Input != 3 {
			t.Fatalf("%s %s dates %+v", test.zone, test.from, report.Days)
		}
	}
}

func TestSummarySelectionKeepsBaseDistribution(t *testing.T) {
	r := twoCallReceipt()
	r.AccountID = "a"
	r.BotID = "bot"
	r.DirectChatID = "direct"
	r.MemberName = "同名"
	r.Calls[1].Model = "model-b"
	other := domain.UsageReceipt{UsageSource: domain.UsageSource{MemberID: "member", MemberName: "同名", AccountID: "a", ChannelName: "群"},
		Time: r.Calls[0].Time, Model: "model-a", Usage: &domain.Usage{InputTokens: 40, CacheReadTokens: 35}}
	unknown := domain.UsageReceipt{UsageSource: domain.UsageSource{AccountID: "a"}, Time: r.Calls[0].Time, Usage: &domain.Usage{InputTokens: 7}}
	unrelated := other
	unrelated.AccountID = "b"
	read := func(q domain.UsageQuery) domain.UsageReport {
		q.AccountID = "a"
		return summaryReport(t, q, domain.UsageSummarySources{}, r, other, unknown, unrelated)
	}
	full := read(domain.UsageQuery{Summary: domain.UsageByAgent})
	agents := full.Rankings["agent"]
	if len(agents) != 3 || agents[0].ID != "bot:bot" || agents[1].ID != "member:member" || agents[1].ChannelName != "群" ||
		agents[2].ID != "unassigned" || agents[2].Name != "" || full.Totals.Input != 132 || full.Totals.CacheRead != 41 || full.Totals.UnknownCacheWrites != 2 ||
		len(full.Rankings["account"]) != 2 || full.Totals.TurnCosts.CoveredCalls != 2 {
		t.Fatalf("invalid base %+v", full)
	}
	selected := read(domain.UsageQuery{Summary: domain.UsageByAgent, AgentID: "member:member"})
	if selected.Totals.Input != 5 || len(selected.Days) != 1 || selected.Days[0].CacheRead != 35 || !slices.Equal(selected.Rankings["agent"], agents) {
		t.Fatalf("selection lost base %+v", selected)
	}
	model := read(domain.UsageQuery{Summary: domain.UsageByModel, Model: "model-b"})
	if len(model.Rankings["model"]) != 3 || model.Totals.Input != 80 || model.Totals.TurnCosts.Partial != 1 || model.Totals.EstimatedUSD != 0 {
		t.Fatalf("split turn incorrectly priced %+v", model)
	}
	missing := read(domain.UsageQuery{Summary: domain.UsageByModel, MissingModel: true})
	if missing.Totals.Input != 7 {
		t.Fatal("missing model selection broadened")
	}
}

func TestSummaryTaskAttribution(t *testing.T) {
	r := twoCallReceipt()
	r.AccountID = "a"
	sources := domain.UsageSummarySources{Completions: []domain.UsageCompletion{{TurnID: r.RunID}}}
	read := func(model string) *int {
		return summaryReport(t, domain.UsageQuery{Summary: domain.UsageByModel, AccountID: "a", Model: model}, sources, r).Totals.CompletedTasks
	}
	if count := read("model-a"); count == nil || *count != 1 {
		t.Fatal("multiple calls counted more than once")
	}
	if count := read("model-b"); count == nil || *count != 0 {
		t.Fatal("wrong model counted")
	}
	r.Calls[1].Model = "model-b"
	for _, model := range []string{"model-a", "model-b"} {
		if count := read(model); count == nil || *count != 1 {
			t.Fatalf("%s did not receive credit for the completed task", model)
		}
	}
	if count := read(""); count == nil || *count != 1 {
		t.Fatal("unfiltered completion lost")
	}
	sources.Completions[0].TurnID = "missing"
	if read("model-b") != nil {
		t.Fatal("missing receipt counted as zero")
	}
}

func TestSummarySameModelAcrossProviders(t *testing.T) {
	first := twoCallReceipt()
	first.ProviderID = "first"
	second := twoCallReceipt()
	second.ProviderID = "second"
	second.RunID = "other"
	q := domain.UsageQuery{Summary: domain.UsageByModel, Model: "model-a"}
	sources := domain.UsageSummarySources{Completions: []domain.UsageCompletion{{TurnID: first.RunID}}}
	both := summaryReport(t, q, sources, first, second)
	models := both.Rankings["model"]
	if len(models) != 2 || models[0].ID == models[1].ID || models[0].Name != models[1].Name || both.Totals.Input != 240 {
		t.Fatalf("same model across providers %+v", both)
	}
	q.ProviderID = "second"
	selected := summaryReport(t, q, sources, first, second)
	if selected.Totals.Input != 120 || *selected.Totals.CompletedTasks != 0 || !slices.Equal(selected.Rankings["model"], models) {
		t.Fatalf("wrong provider selected %+v", selected)
	}
}

func TestSummaryMissingUsageIsNotZero(t *testing.T) {
	from := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	q := domain.UsageQuery{Summary: domain.UsageByModel, From: from, To: from.AddDate(0, 0, 2), Location: time.UTC}
	r := domain.UsageReceipt{Time: from, Model: "a"}
	missing := summaryReport(t, q, domain.UsageSummarySources{}, r)
	if !missing.Totals.Incomplete || len(missing.Days) != 3 || !missing.Days[0].Incomplete || missing.Days[1].Incomplete || missing.Days[2].Incomplete {
		t.Fatalf("missing day treated as zero %+v", missing)
	}
	r.Calls = []domain.UsageCall{
		{Time: from, Model: "a", UsageTokens: domain.UsageTokens{Input: 15}},
		{Time: from.AddDate(0, 0, 1), Model: "b", UsageTokens: domain.UsageTokens{Input: -1}},
	}
	mixed := summaryReport(t, q, domain.UsageSummarySources{}, r)
	if mixed.Totals.Input != 15 || !mixed.Totals.Incomplete || mixed.Days[0].Incomplete || !mixed.Days[1].Incomplete || mixed.Days[2].Incomplete {
		t.Fatalf("lost lower bound %+v", mixed)
	}
	q.Model = "a"
	if got := summaryReport(t, q, domain.UsageSummarySources{}, r); got.Totals.Incomplete {
		t.Fatal("unrelated missing receipt affected selected model")
	}
}

func TestSummaryAllDatesFillsGaps(t *testing.T) {
	r := twoCallReceipt()
	r.Calls[1].Time = r.Calls[0].Time.AddDate(0, 0, 2)
	report := summaryReport(t, domain.UsageQuery{Summary: domain.UsageByModel}, domain.UsageSummarySources{}, r)
	if len(report.Days) != 3 || report.Days[1].UsageTotals != (domain.UsageTotals{}) {
		t.Fatalf("missing calendar day %+v", report.Days)
	}
}

func TestSummaryAtMidnightTransition(t *testing.T) {
	for _, test := range []struct{ zone, date, start, end string }{
		{"America/Santiago", "2026-09-06", "2026-09-06T04:00:00Z", "2026-09-07T03:00:00Z"},
		{"America/Havana", "2026-03-08", "2026-03-08T05:00:00Z", "2026-03-09T04:00:00Z"},
		{"America/Havana", "2024-11-03", "2024-11-03T04:00:00Z", "2024-11-04T05:00:00Z"},
		{"Asia/Shanghai", "2026-09-06", "2026-09-05T16:00:00Z", "2026-09-06T16:00:00Z"},
	} {
		t.Run(test.zone+"/"+test.date, func(t *testing.T) {
			zone, err := time.LoadLocation(test.zone)
			if err != nil {
				t.Fatal(err)
			}
			first, _ := time.Parse(time.RFC3339, test.start)
			end, _ := time.Parse(time.RFC3339, test.end)
			var r domain.UsageReceipt
			for i, at := range []time.Time{first.Add(-time.Nanosecond), first, end.Add(-30 * time.Minute), end} {
				r.Calls = append(r.Calls, domain.UsageCall{Time: at, UsageTokens: domain.UsageTokens{Input: 1 << i}})
			}
			for _, location := range []*time.Location{zone, time.UTC} {
				day, err := time.ParseInLocation(time.DateOnly, test.date, location)
				if err != nil {
					t.Fatal(err)
				}
				q := domain.UsageQuery{Summary: domain.UsageByModel, From: day, To: day, Location: zone}
				report := summaryReport(t, q, domain.UsageSummarySources{}, r)
				if len(report.Days) != 1 || report.Days[0].Date != test.date || report.Days[0].Input != 6 || report.Totals.Input != 6 {
					t.Errorf("%v returned %+v", day, report.Days)
				}
			}
		})
	}
}

func TestSummaryFillsCalendarDaysAroundMidnightGap(t *testing.T) {
	zone, err := time.LoadLocation("America/Santiago")
	if err != nil {
		t.Fatal(err)
	}
	first := time.Date(2026, 9, 5, 0, 0, 0, 0, time.UTC)
	report := summaryReport(t, domain.UsageQuery{Summary: domain.UsageByModel, Location: zone, From: first, To: first.AddDate(0, 0, 2)}, domain.UsageSummarySources{})
	if !slices.Equal(report.Days, []domain.UsageDay{{Date: "2026-09-05"}, {Date: "2026-09-06"}, {Date: "2026-09-07"}}) {
		t.Fatalf("daily axis %+v", report.Days)
	}
}
