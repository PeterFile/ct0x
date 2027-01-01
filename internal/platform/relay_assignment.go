package platform

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"agentworkspace/internal/domain"
)

var (
	relayPlanPrefix       = regexp.MustCompile(`(?i)^(?:请?按(?:公开)?职责(?:分工|安排人|找人)?|在共享工作区|(?:please )?(?:assign by role|in the shared workspace|split this work in order))[,，：:。.\s]*`)
	relayStepBreak        = regexp.MustCompile(`(?i)(?:→|->|[，,、。；;\n]|\.\s+)\s*(?:(?:再|接着|随后|然后|接下来|最后|(?:and )?(?:then|finally)\b)\s*)?|再|\s+(?:and )?then\s+`)
	relayShortAddress     = regexp.MustCompile(`^@\p{Han}+\s+\S`)
	relayMessagePrefix    = regexp.MustCompile(`^(?:@|请?(?:发消息给|发给|交给|转交给|委托|给[^：:]+发(?:送消息|消息|条消息)))`)
	relayNamePrefix       = regexp.MustCompile(`(?i)^(?:先?(?:请?(?:安排|让|由)|请|选|找|麻烦)|(?:ask|have|send to)\s+)`)
	relayTransferCue      = regexp.MustCompile(`(?i)交给|转给|转交|发给|派给|委托|第[一二三四五0-9]+步|下一步|共享(?:工作区|目录)|/workspace\b|\b(?:send|pass) to\b|\bask\s+.+?\s+to\b|\bshared workspace\b`)
	relayNamedLabel       = regexp.MustCompile(`^[\pL][\pL\pN @_.-]{0,119}[：:]`)
	relayWithheldText     = regexp.MustCompile(`(?i)不(?:要|能|许|用|必|得)|别|禁止|未确认|等我|先问我|确认后|暂缓|撤销|撤回|停止|如果|假如|若|示例|引用|摘自|私聊|私人聊天|[?“”「」"？]|\b(?:private|if|do not|don['’]t|never|cancel|until|unless)\b`)
	relayAddressedStep    = regexp.MustCompile(`^(?:发消息给|发给|交给|转交给|委托)?\s*@?([^：:]+?)\s*[：:]\s*(.+)$`)
	relayMessageRecipient = regexp.MustCompile(`^给\s*@?([^：:]+?)(?:发送消息|发消息|发条消息)\s*[：:]\s*(.+)$`)
	relayAskPerson        = regexp.MustCompile(`(?i)^ask (.+?) to (.+)$`)
	relayTopic            = regexp.MustCompile(`(?i)^(?:把(?:.+的)?([^的]+?)交给(?:合适|对口|相应)的\s*(?:Bot|同事)\s*(?:做|处理)?|写入(?:.+的)?([^的]+?)文件|(?:please )?delegate .+ to the colleague responsible for (.+)|把.+交给负责(.+?)的\s*(?:Bot|同事)处理)$`)
	relayAnonymousPrefix  = regexp.MustCompile(`(?i)^assign someone to\s+`)
	relayRewriteFile      = regexp.MustCompile(`(?i)写回|原地(?:编辑|修改|更新)|(?:覆盖|覆写|修改|更新|替换|写入)\s*(?:原[始有来]?|输入|源|旧|同一|同名|已有|上一步)的?(?:文件|文档|数据|输出|输入)|\b(?:overwrite|in[- ]place|write back)\b`)
	relayWriteTarget      = regexp.MustCompile(`(?i)(?:覆盖|覆写|修改|更新|替换|写入|(?:保存|另存|输出|导出)[为到]?|\b(?:save as|write to|update|replace)\b)\s*['\x60]?([a-z0-9_-]+\.(?:md|txt|csv))`)
	relayDutyBreak        = regexp.MustCompile(`(?i)[，,。；;]|\s+and\s+`)
)

type relayChoices map[domain.ID]domain.BotRosterEntry

func relayAssignments(text string, people []domain.BotRosterEntry) ([]domain.RelayTask, bool, error) {
	text = strings.TrimRight(strings.TrimSpace(text), "。.")
	header := relayPlanPrefix.FindString(text)
	body := strings.TrimSpace(strings.TrimPrefix(text, header))
	parts := relayStepBreak.Split(body, 5)
	singleRole := !strings.HasPrefix(body, "写入") && relayTopic.MatchString(body)
	if header == "" && !singleRole && !relayFollows(body, parts) {
		return nil, false, nil
	}

	unclear := domain.Problem{Code: domain.Invalid, Message: "未能确认完整分工。请用「按职责分工，姓名：任务 → 姓名：任务」写明每位同事和任务。"}
	if len(parts) > 4 || relayWithheldText.MatchString(text) || len(parts) == 1 && header == "" && !singleRole {
		return nil, true, unclear
	}
	direct := header == "" && relayMessagePrefix.MatchString(body)
	shared := strings.Contains(header, "共享") || strings.Contains(strings.ToLower(header), "workspace")
	steps := make([]domain.RelayTask, len(parts))
	options := make([]relayChoices, len(parts))
	outputs := make(map[string]bool, len(parts))
	for i, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" || direct && !relayMessagePrefix.MatchString(part) {
			return nil, true, unclear
		}
		content, choices := relayCandidates(part, people, header != "")
		if len(choices) == 0 {
			return nil, true, unclear
		}
		options[i] = choices
		if shared && i == 0 && content == part {
			content = text[:len(text)-len(body)+len(part)]
		}
		steps[i].Content = content
		if len(parts) > 1 || shared {
			if i > 0 {
				steps[i].Input = steps[i-1].Output
				if relayRewriteFile.MatchString(content) {
					return nil, true, unclear
				}
				for _, target := range relayWriteTarget.FindAllStringSubmatch(content, -1) {
					if outputs[strings.ToLower(target[1])] {
						return nil, true, unclear
					}
				}
			}
			name := relayAssignmentOutput(content, i+1)
			if outputs[name] {
				ext := "md"
				if name == "data.csv" && (strings.HasSuffix(content, "数据") || strings.HasSuffix(strings.ToLower(content), "csv")) {
					ext = "csv"
				}
				name = fmt.Sprintf("step-%d.%s", i+1, ext)
			}
			steps[i].Output = name
			outputs[name] = true
		}
	}
	for range steps {
		next := slices.IndexFunc(options, func(c relayChoices) bool { return len(c) == 1 })
		if next < 0 {
			return nil, true, unclear
		}
		for id, p := range options[next] {
			steps[next].RecipientID, steps[next].RecipientName, steps[next].PublicRole = id, p.Name, p.Role
			for _, pool := range options {
				delete(pool, id)
			}
		}
	}
	return steps, true, nil
}

func relayFollows(body string, parts []string) bool {
	lead := relayMessagePrefix.FindString(body)
	if lead == "" {
		lead = relayNamePrefix.FindString(body)
	}
	if lead == "" {
		return false
	}
	if relayTransferCue.MatchString(handoffBack.ReplaceAllString(strings.TrimPrefix(body, lead), "")) {
		return true
	}
	for _, part := range parts[1:] {
		part = strings.TrimSpace(part)
		if strings.HasPrefix(part, "@") && !strings.ContainsAny(part, ":：") && strings.Contains(part, " 的") || strings.HasPrefix(strings.ToLower(part), "ask whether ") {
			continue
		}
		if relayNamePrefix.MatchString(part) || relayNamedLabel.MatchString(part) || relayMessagePrefix.MatchString(part) || relayAnonymousPrefix.MatchString(part) {
			return true
		}
	}
	return false
}

func relayCandidates(part string, people []domain.BotRosterEntry, roles bool) (string, relayChoices) {
	choices := relayChoices{}
	topic := relayTopic.FindStringSubmatch(part)
	prefix := relayNamePrefix.FindString(part)
	envelope := relayMessagePrefix.FindString(part)
	named := prefix != "" || envelope != ""
	if topic != nil || relayAnonymousPrefix.MatchString(part) || roles && !named && !relayNamedLabel.MatchString(part) {
		return part, relayDutyCandidates(part, topic, people)
	}
	if !roles && !named {
		return "", nil
	}

	name, content, address := "", "", ""
	rest := strings.TrimSpace(strings.TrimPrefix(part, prefix))
	adjacent := false
	if m := relayAskPerson.FindStringSubmatch(part); m != nil {
		name, content = m[1], m[2]
	} else if m := relayMessageRecipient.FindStringSubmatch(rest); m != nil {
		name, content = m[1], m[2]
		address = strings.TrimPrefix(strings.TrimSpace(strings.TrimPrefix(rest, "给")), "@")
	} else if m := relayAddressedStep.FindStringSubmatch(rest); m != nil {
		name, content = m[1], m[2]
		address = name + rest[strings.IndexAny(rest, "：:"):]
	} else {
		if envelope != "" {
			if !roles && !relayShortAddress.MatchString(part) {
				return "", nil
			}
			rest = strings.TrimSpace(strings.TrimPrefix(part, envelope))
		}
		rest = strings.TrimSpace(strings.TrimPrefix(rest, "@"))
		for _, p := range people {
			if len(p.Name) > len(name) && strings.HasPrefix(rest, p.Name) {
				name = p.Name
			}
		}
		raw := strings.TrimPrefix(rest, name)
		content = strings.TrimSpace(raw)
		adjacent = raw == content
		if envelope == "@" && !roles && strings.ContainsFunc(name, unicode.IsSpace) {
			return "", nil
		}
	}
	if name == "" || content == "" || relayTransferCue.MatchString(content) || classifyHandoff("", content) != ordinaryHandoff {
		return "", nil
	}
	address = normalizeRelayName(address)
	for _, p := range people {
		if address != "" && len(p.Name) > len(name) && strings.HasPrefix(address, normalizeRelayName(p.Name)) {
			return "", nil
		}
		if !strings.EqualFold(p.Name, name) {
			continue
		}
		if p.Self || p.Primary || p.ID == "" || len(choices) != 0 || adjacent && !relayStartsAction(content, p.Role) {
			return "", nil
		}
		choices[p.ID] = p
	}
	return content, choices
}

func normalizeRelayName(text string) string {
	text = strings.ToLower(strings.Join(strings.Fields(strings.ReplaceAll(text, "：", ":")), " "))
	return strings.ReplaceAll(strings.ReplaceAll(text, " :", ":"), ": ", ":")
}

func relayStartsAction(content, role string) bool {
	first, _ := utf8.DecodeRuneInString(content)
	if !unicode.Is(unicode.Han, first) {
		return false
	}
	if strings.ContainsRune("把为从给用先按将据", first) || strings.HasPrefix(content, "整理") {
		return true
	}
	for _, phrase := range relayDutyBreak.Split(role, -1) {
		if strings.HasPrefix(strings.TrimPrefix(strings.TrimSpace(phrase), "负责"), string(first)) {
			return true
		}
	}
	return false
}

func relayDutyCandidates(part string, topic []string, people []domain.BotRosterEntry) relayChoices {
	task := relayAnonymousPrefix.ReplaceAllString(strings.ToLower(part), "")
	if topic != nil {
		task = strings.ToLower(strings.Join(topic[1:], ""))
	}
	task, _, _ = strings.Cut(task, " for ")
	chars := []rune(task)
	if len(chars) < 2 {
		return nil
	}
	if i := strings.LastIndex(task, "的"); topic == nil && i >= len(string(chars[:2])) {
		task = string(chars[:2]) + task[i+len("的"):]
	}
	choices := relayChoices{}
	for _, p := range people {
		if p.ID == "" || p.Name == "" || p.Self || p.Primary {
			continue
		}
		for _, phrase := range relayDutyBreak.Split(strings.ToLower(p.Role), -1) {
			phrase = strings.TrimPrefix(strings.TrimSpace(phrase), "负责")
			if strings.HasPrefix(task, "写") && strings.HasPrefix(phrase, "撰写") {
				phrase = strings.TrimPrefix(phrase, "撰")
				object := strings.TrimPrefix(task, "写")
				if strings.HasSuffix(phrase, "和"+object) || strings.HasSuffix(phrase, "与"+object) {
					choices[p.ID] = p
					break
				}
			}
			if task == phrase || strings.HasPrefix(phrase, task+"和") || strings.HasPrefix(phrase, task+"与") || topic != nil && strings.HasSuffix(phrase, task) {
				choices[p.ID] = p
				break
			}
		}
	}
	return choices
}

func relayAssignmentOutput(text string, n int) string {
	switch {
	case strings.Contains(text, "审校") || strings.Contains(text, "校对"):
		return "review.md"
	case strings.Contains(text, "草稿") || strings.Contains(text, "写稿"):
		return "draft.md"
	case strings.Contains(text, "数据"):
		return "data.csv"
	case strings.Contains(text, "日程"):
		return "schedule.md"
	case strings.Contains(text, "调研"):
		return "research.md"
	case strings.Contains(text, "一页") || strings.Contains(text, "摘要"):
		return "summary.md"
	}
	return fmt.Sprintf("step-%d.md", n)
}
