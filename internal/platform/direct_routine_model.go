package platform

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"

	"agentworkspace/internal/domain"
)

func routinePrompt(in domain.DirectRoutineInput) string {
	return " You are reviewing one private schedule request. Do not call tools, access files, execute work or claim success. Return ONLY one JSON object: " + `{"reply":"brief summary","proposal":{"kind":"` + in.Action + `","title":"the user's exact task name","content":"exact user text of the work only","rule":{"kind":"weekly","time":"09:00","timezone":"` + in.Timezone + `","weekdays":[1,2,3,4,5]}}. Only include the current user's literal work and name. For edits use the exact plan name and empty content. A daily rule omits weekdays; monthly replaces weekdays with day (1-31). Sunday is 0. No other fields. Ambiguous, unsupported or multiple schedules MUST use {"reply":"clarification","proposal":null}. The user must confirm separately.`
}

func completeRoutineFields(raw json.RawMessage) bool {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	for {
		item, err := decoder.Token()
		if err == io.EOF {
			return true
		}
		if err != nil || item == nil {
			return false
		}
	}
}

func decodeRoutineRule(raw json.RawMessage, zone string) (domain.ScheduleRule, bool) {
	var r domain.ScheduleRule
	if json.Unmarshal(raw, &r) != nil || r.Timezone != zone {
		return r, false
	}
	fields := map[string]any{"kind": &r.Kind, "time": &r.Time, "timezone": &r.Timezone}
	switch r.Kind {
	case "daily":
	case "weekly":
		fields["weekdays"] = &r.Weekdays
	case "monthly":
		fields["day"] = &r.Day
	default:
		return r, false
	}
	return r, decodeActionObject(raw, fields)
}

var namedRoutineDays = regexp.MustCompile(`每逢(?:礼拜|周|星期)[日天一二三四五六1-7](?:[、,，和及跟至到与](?:礼拜|周|星期)?[日天一二三四五六1-7])*`)

func matchesRoutineConstraints(text string, rule domain.ScheduleRule) bool {
	times := routineHour.FindAllStringSubmatch(text, 2)
	if len(times) != 1 {
		return false
	}
	h, m, ok := routineTime(times[0])
	if !ok || fmt.Sprintf("%02d:%02d", h, m) != rule.Time {
		return false
	}
	if days := namedRoutineDays.FindString(text); days != "" {
		expected, actual := routineDays(days), slices.Clone(rule.Weekdays)
		slices.Sort(expected)
		slices.Sort(actual)
		return rule.Kind == "weekly" && slices.Equal(expected, actual)
	}
	period := routinePeriod.FindStringSubmatch(text)
	if period == nil {
		return false
	}
	if period[0] == "每天" || period[0] == "每日" {
		return rule.Kind == "daily"
	}
	if period[1] != "" {
		return rule.Kind == "monthly" && routineNumber(period[1]) == rule.Day
	}
	if !strings.HasPrefix(period[0], "每") {
		return false
	}
	expected, actual := routineDays(period[0]), slices.Clone(rule.Weekdays)
	slices.Sort(expected)
	slices.Sort(actual)
	return rule.Kind == "weekly" && slices.Equal(expected, actual)
}

func modelRoutine(r domain.Reader, c domain.DirectChat, a directAction, text string, p *domain.DirectRoutine) bool {
	reply, raw, ok := actionReply(text)
	if !ok || raw == nil || !completeRoutineFields(raw) || embeddedTeamProposal(reply) {
		return false
	}
	var kind, title, task string
	var rule json.RawMessage
	if !decodeActionObject(raw, map[string]any{"kind": &kind, "title": &title, "content": &task, "rule": &rule}) ||
		kind != a.routine.Action || !teamField(title, 120) || !strings.Contains(a.task, title) {
		return false
	}
	p.Rule, ok = decodeRoutineRule(rule, a.routine.Timezone)
	if !ok || !matchesRoutineConstraints(a.task, p.Rule) {
		return false
	}
	if kind == "edit_schedule" {
		current, err := findRoutine(r, c, title)
		if err != nil || task != "" || current.ID != a.routine.ScheduleID || current.Version != a.routine.Version {
			return false
		}
		p.Title, p.Target, p.Previous = current.Title, current.Target, &current
	} else {
		if kind != "create_schedule" || !teamField(task, 1000) || !strings.Contains(a.task, task) || !strings.Contains(task, title) || !routineEligible(task) {
			return false
		}
		p.Title, p.Target = title, routineTarget(c, task)
	}
	return true
}

func suggestRoutine(task, zone string, p *domain.DirectRoutine, c domain.DirectChat) {
	task = routineTrim(routineLead.ReplaceAllString(routineTrim(task), ""))
	p.Title, p.Target = routineTitle(task), routineTarget(c, task)
	p.Suggested = true
	p.Rule = domain.ScheduleRule{Kind: "daily", Timezone: zone, Time: "09:00"}
	switch {
	case strings.HasSuffix(task, "周报") || strings.HasSuffix(task, "周结") || strings.HasSuffix(task, "周简报"):
		p.Rule.Kind, p.Rule.Weekdays = "weekly", []int{1}
	case strings.HasSuffix(task, "月报") || strings.HasSuffix(task, "月结"):
		p.Rule.Kind, p.Rule.Day = "monthly", 1
	case strings.HasSuffix(task, "晚报"):
		p.Rule.Time = "18:00"
	}
}

func (s *Service) routineReply(ctx context.Context, tx domain.Transaction, j directJob, a directAction, receipt domain.ExecutionReceipt, message *domain.Message) *domain.DirectRoutine {
	input := a.routine
	p := domain.DirectRoutine{SourceID: j.turn.MessageID, SourceTurnID: j.turn.ID, ChatID: j.chat.ID, MessageID: message.ID, BotVersion: j.bot.UpdatedAt, Timezone: input.Timezone}
	if a.kind == planRoutine {
		text := message.Content
		message.Content = "未获得可核对的定时方案。请说明一项任务、时区和执行时间。"
		if !modelRoutine(tx, j.chat, a, text, &p) {
			return nil
		}
	} else {
		if input.Action != "suggest" || !j.bot.Primary || receipt.Provider == nil || receipt.Provider.Outcome != domain.ModelResponse ||
			receipt.Interruption != "" || receipt.WriteEvidence == domain.WriteInputNotSent {
			return nil
		}
		repeated, err := tx.RepeatedDirectTask(j.turn, now().AddDate(0, 0, -30))
		if err != nil || !repeated {
			return nil
		}
		suggestRoutine(a.task, input.Timezone, &p, j.chat)
	}
	bot, err := tx.Bot(j.chat.BotID)
	if err != nil || !bot.UpdatedAt.Equal(j.bot.UpdatedAt) || p.Suggested && !bot.Primary {
		return nil
	}
	if err := s.previewRoutine(ctx, tx, j.chat, &p); err != nil {
		if !p.Suggested {
			message.Content = routineProblem(err)
		}
		return nil
	}
	if !p.Suggested {
		message.Content = "请确认定时工作"
	}
	return &p
}

func routineAction(r domain.Reader, j directJob, msg domain.Message) (directAction, error) {
	in, err := r.DirectRoutineInput(j.turn.ID)
	if err != nil {
		return directAction{}, err
	}
	if in.Action == "create_schedule" || in.Action == "edit_schedule" {
		if !routineEligible(msg.Content) || !validRoutineZone(in.Timezone) {
			return directAction{}, domain.Forbidden
		}
		return directAction{kind: planRoutine, task: msg.Content, routine: in}, nil
	}
	if !canSuggestBot(msg.Content) || !routineEligible(msg.Content) {
		return directAction{}, nil
	}
	repeated, err := r.RepeatedDirectTask(j.turn, now().AddDate(0, 0, -30))
	if err != nil || !repeated {
		return directAction{}, err
	}
	if routineCadence.MatchString(routineTrim(msg.Content)) {
		if !j.bot.Primary || !validRoutineZone(in.Timezone) {
			return directAction{}, nil
		}
		in.Action = "suggest"
		return directAction{task: msg.Content, routine: in}, nil
	}
	return directAction{kind: suggestTeam, task: msg.Content}, nil
}

func (s *Service) routineRequest(ctx context.Context, tx domain.Transaction, c domain.DirectChat, admission *directAdmission, msg domain.Message, in domain.DirectMessageInput, origin domain.DirectInputOrigin) (domain.DirectRoutineInput, bool, error) {
	if origin != domain.DirectLocalInput || c.Branch != nil || msg.ReplyToMessageID != "" || len(in.AttachmentIDs) > 0 || msg.SourceKind != domain.SourceUser || msg.SenderID != c.OwnerID || msg.InheritedAuthor != "" {
		return domain.DirectRoutineInput{}, false, nil
	}
	parsed, matched := parseRoutine(in.Content, in.Timezone, now())
	if !matched {
		return domain.DirectRoutineInput{}, false, nil
	}
	request, err := s.localRoutine(ctx, tx, c, admission.bot, msg, parsed)
	return request, request.Action == "", err
}
