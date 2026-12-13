package routeproposal_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

func TestDecodeBindsTaskTextWithinTheRequest(t *testing.T) {
	in := input()
	in.Message = "按刚才讨论的开始做。补充要求：全部检查通过。"
	in.TextSources = []routeproposal.TextSourceCandidate{
		{ID: "trusted-original-goal", Text: "目标：核对报告中的件数。"},
		{ID: "trusted-original-requirement", Text: "补充要求：逐项核对乙区清册。\n保留原顺序。"},
	}
	request := build(t, in)
	var prompt struct {
		CurrentMessageRef string                       `json:"current_message_ref"`
		TextSources       []struct{ Ref, Text string } `json:"text_sources"`
	}
	if err := json.Unmarshal([]byte(request.Prompt()), &prompt); err != nil {
		t.Fatal(err)
	}
	if prompt.CurrentMessageRef != "U0" || len(prompt.TextSources) != 2 || prompt.TextSources[0].Ref != "U1" ||
		prompt.TextSources[0].Text != in.TextSources[0].Text || prompt.TextSources[1].Ref != "U2" ||
		prompt.TextSources[1].Text != in.TextSources[1].Text || strings.Contains(request.Prompt(), "trusted-original-") {
		t.Fatalf("unexpected model source catalogue: %s", request.Prompt())
	}
	in.TextSources[0].ID, in.TextSources[1].Text = "another-goal", "补充要求：改用其他清册。"
	anotherRequest := build(t, in)

	for _, tc := range []struct {
		name, ref, quote string
		source           domain.ID
	}{
		{"current", "U0", "全部检查通过", ""},
		{"previous", "U2", "逐项核对乙区清册。\n保留原顺序。", "trusted-original-requirement"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := taskTextProposal(t, "new_work", `"U1"`, tc.ref, tc.quote)
			p, err := request.Decode(strings.NewReader(body))
			if err != nil || p.ObjectiveMessageID != "trusted-original-goal" ||
				p.Requirement == nil || *p.Requirement != (routeproposal.SupplementalRequirement{MessageID: tc.source, Quote: tc.quote}) {
				t.Fatalf("bound proposal = %+v, error = %v", p, err)
			}
			if tc.ref == "U2" {
				reject(t, anotherRequest, strings.NewReader(body))
			}
		})
	}
}

func TestDecodeRejectsInvalidTaskTextProvenance(t *testing.T) {
	in := input()
	long := strings.Repeat("甲", routeproposal.MaxRequirementBytes/3+1)
	in.Message = "请开始，必须满足 " + long + "。"
	in.Quote.Message = "引文里有别人写的条件"
	in.TextSources = []routeproposal.TextSourceCandidate{
		{ID: "local-source", Text: "补充要求：逐项核对乙区清册。字形：e\u0301。"},
	}
	r := build(t, in)
	grounded := taskTextProposal(t, "new_work", `"U1"`, "U1", "逐项核对乙区清册")
	for name, raw := range map[string]string{
		"unknown requirement source":    taskTextProposal(t, "new_work", "null", "U2", "逐项核对乙区清册"),
		"raw message id":                taskTextProposal(t, "new_work", "null", "local-source", "逐项核对乙区清册"),
		"paraphrased quote":             taskTextProposal(t, "new_work", "null", "U1", "逐项核查乙区清册"),
		"unicode-normalized quote":      taskTextProposal(t, "new_work", "null", "U1", "é"),
		"quoted reply only":             taskTextProposal(t, "new_work", "null", "U0", in.Quote.Message),
		"whitespace":                    taskTextProposal(t, "new_work", "null", "U0", " "),
		"multibyte requirement limit":   taskTextProposal(t, "new_work", "null", "U0", long),
		"hold requirement":              taskTextProposal(t, "hold_work", "null", "U1", "逐项核对乙区清册"),
		"clarification requirement":     strings.Replace(taskTextProposal(t, "clarify", "null", "U1", "逐项核对乙区清册"), `"clarification":null`, `"clarification":"确认哪份清册？"`, 1),
		"current message objective":     taskTextProposal(t, "new_work", `"U0"`, "U1", "逐项核对乙区清册"),
		"unknown objective source":      taskTextProposal(t, "new_work", `"U2"`, "U1", "逐项核对乙区清册"),
		"discussion objective":          taskTextProposal(t, "discuss", `"U1"`, "U1", "逐项核对乙区清册"),
		"retired field":                 strings.Replace(valid, "supplemental_requirement", "acceptance_criterion", 1),
		"missing objective field":       strings.Replace(valid, `,"objective_ref":null`, "", 1),
		"missing requirement field":     strings.Replace(valid, `,"supplemental_requirement":null`, "", 1),
		"extra requirement field":       strings.Replace(grounded, `"source_ref":"U1"`, `"source_ref":"U1","authorized":true`, 1),
		"duplicate requirement field":   strings.Replace(grounded, `"source_ref":"U1"`, `"source_ref":"U1","source_ref":"U0"`, 1),
		"requirement wrong JSON shape":  strings.Replace(valid, `"supplemental_requirement":null`, `"supplemental_requirement":[]`, 1),
		"requirement missing source":    strings.Replace(grounded, `"source_ref":"U1",`, "", 1),
		"requirement missing quotation": strings.Replace(grounded, `,"quote":"逐项核对乙区清册"`, "", 1),
	} {
		t.Run(name, func(t *testing.T) { reject(t, r, strings.NewReader(raw)) })
	}
}

func taskTextProposal(t *testing.T, intent, objective, ref, quote string) string {
	t.Helper()
	requirement, err := json.Marshal(struct {
		Ref   string `json:"source_ref"`
		Quote string `json:"quote"`
	}{Ref: ref, Quote: quote})
	if err != nil {
		t.Fatal(err)
	}
	raw := strings.Replace(valid, `"new_work"`, `"`+intent+`"`, 1)
	raw = strings.Replace(raw, `"objective_ref":null`, `"objective_ref":`+objective, 1)
	return strings.Replace(raw, `"supplemental_requirement":null`, `"supplemental_requirement":`+string(requirement), 1)
}

func TestDecodeBindsDynamicHistoryReferences(t *testing.T) {
	in := input()
	for i := 1; i <= 10; i++ {
		text := fmt.Sprintf("历史目的 %d", i)
		if i == 10 {
			text = strings.Repeat("甲", 400) + "核对第十条原话"
		}
		in.TextSources = append(in.TextSources, routeproposal.TextSourceCandidate{ID: domain.ID(fmt.Sprintf("user-%d", i)), Text: text})
	}
	request := build(t, in)
	valid := taskTextProposal(t, "new_work", `"U10"`, "U10", "核对第十条原话")
	got, err := request.Decode(strings.NewReader(valid))
	if err != nil || got.ObjectiveMessageID != "user-10" || got.Requirement == nil || got.Requirement.MessageID != "user-10" {
		t.Fatalf("dynamic history reference did not bind to its source: %+v, %v", got, err)
	}
	reject(t, request, strings.NewReader(strings.ReplaceAll(valid, "U10", "U11")))
}
