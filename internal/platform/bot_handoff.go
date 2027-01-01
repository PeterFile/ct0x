package platform

import (
	"context"
	"errors"
	"net/url"
	"regexp"
	"strings"
	"unicode"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/remote"
)

var handoffAddress = regexp.MustCompile(`^(?:请)?(?:发给|发消息给|交给|转交给|委托)\s*@?([^：:\r\n]{1,120})[：:]\s*(.+)$`)
var handoffMessage = regexp.MustCompile(`^(?:请)?给\s*@?([^：:\r\n]{1,120})(?:发送消息|发消息|发条消息)\s*[：:]\s*(.+)$`)
var handoffSeparator = regexp.MustCompile(`[：:]`)
var handoffNameSeparator = regexp.MustCompile(`[\s\p{Zs}]*[：:][\s\p{Zs}]*`)
var handoffReportedName = regexp.MustCompile(`(?:[\s\p{Zs}])(?:刚才|曾经?|之前)?(?:说过|提到过|写道|说|回复)$`)

const handoffBreaks = "\r\n\v\f\u0085\u2028\u2029"

const handoffAction = `(?:发(?:送|出|给|消息|信|起交接|这条|一条|[了呀吧啊哦。！!，,；;？?\s]|$)|转发|转交|转给|交给|交由|投递|交接|联系|执行|派工|委托)`

var discussedHandoff = regexp.MustCompile(`(?i)^(?:>|＞|\x60|(?:刚才|曾经?|之前)?(?:说过|提到过|写道|说[：:]|回复[：:]))` +
	`|(?:这|那|上面)(?:句|段|条)?(?:话|指令|消息|命令|说法).{0,16}(?:什么(?:意思|含义)|何意|怎么(?:理解|解释)|会不会(?:发|执行|交接))` +
	`|\bwhat does (?:this|that) (?:command |message )?mean\b`)

var withheldHandoff = regexp.MustCompile(`(?i)` +
	`(?:` + pauseAction + `|不允许|取消|撤回|撤销|停止|推迟)(?:\s+|直接|实际|自动|立即|马上|现在|真的?|再|去|这次|这条消息|本次)*` + handoffAction +
	`|(?:如果|假如|只有|除非|仅当|若|等到?|待|稍后|晚点|以后|能否|是否|可以)[^。；;？！?!]*` + handoffAction +
	`|先问我|先征得|(?:发送|交接)前(?:先)?(?:问|确认|征得)|(?:等待?|待)我` + approval + `|(?:替我|代我|代替我|帮我|自行|自动)(?:确认|同意|批准|授权)(?:这次|本次)?` + handoffAction +
	`|^(?:示例|例句|举例|转述|引用)[：:]|(?:只是?|仅是?|是|作为|属于|纯属|仅供|用来)(?:我|一?[句条个段]|做|作|在|用于)*(?:示例|样例|例子|举例|演示|转述|引用|模拟|草稿)` +
	`|\b(?:(?:do not|don['’]t|never|stop|cancel) (?:actually )?(?:send|forward|execute|dispatch|deliver)|hold off|wait (?:for|until)|only if|just (?:an? )?(?:example|quote))\b`)

var handoffEscapes = regexp.MustCompile(`(?:%[0-9a-fA-F]{2})+`)

func publicHandoffText(text string) string {
	if branchInternalLink.MatchString(text) {
		return ""
	}
	decoded := text
	for depth := 0; handoffEscapes.MatchString(decoded); depth++ {
		if depth == 2 {
			return ""
		}
		decoded = handoffEscapes.ReplaceAllStringFunc(decoded, func(part string) string {
			raw, _ := url.PathUnescape(part)
			return raw
		})
		if branchInternalLink.MatchString(decoded) || publicBotText(decoded) != decoded {
			return ""
		}
	}
	return publicBotText(text)
}

func privateHandoff(p domain.HandoffPreview) bool {
	return p.Content == "" || publicHandoffText(p.Content) != p.Content || publicHandoffText(p.RecipientName) != p.RecipientName
}

var sensitiveHandoff = domain.Problem{Code: domain.Invalid, Message: "请填写交接内容，不要包含凭据、带参数的链接或私有文件链接"}
var staleHandoff = domain.Problem{Code: domain.PreconditionFailed, Message: "交接对象、权限或执行配置已变化，请重新发起交接"}

func directContactRule(text string) domain.BotContactMode {
	if strings.ContainsAny(text, handoffBreaks) {
		return ""
	}
	text = strings.ToLower(strings.ReplaceAll(strings.TrimSpace(text), " ", ""))
	text = strings.TrimRight(text, "。！!.")
	text = strings.TrimPrefix(text, "请")
	if rest, ok := strings.CutPrefix(text, "记住"); ok {
		text = strings.TrimLeft(rest, "，,：:")
	}
	text = strings.ReplaceAll(text, "其它", "其他")
	text = strings.ReplaceAll(text, ",", "，")
	switch text {
	case "askmebeforecontactingotherbots", "不要私下联系其他bot，先问我", "联系其他bot前先问我", "私下联系其他bot前先问我", "联系其他bot前先征得我的同意":
		return domain.ContactAsk
	case "donotcontactotherbots", "不要私下联系其他bot", "不要联系其他bot", "禁止联系其他bot", "禁止私下联系其他bot":
		return domain.ContactDeny
	case "allowcontactingotherbots", "允许联系其他bot", "允许私下联系其他bot", "可以私下联系其他bot":
		return domain.ContactAllow
	}
	return ""
}

func (s *Service) BotMessaging(ctx context.Context) (domain.BotMessaging, error) {
	return view(ctx, s, func(r domain.Reader) (domain.BotMessaging, error) {
		rule, err := r.BotContactRule("")
		return domain.BotMessaging{Enabled: rule.Mode == domain.ContactAllow, Version: rule.Version}, err
	})
}

func (s *Service) SetBotMessaging(ctx context.Context, in domain.BotMessagingInput, m domain.Mutation) (domain.BotMessaging, error) {
	if remote.DeviceID(ctx) != "" {
		return domain.BotMessaging{}, domain.Forbidden
	}
	if in.Enabled == nil || in.Version < 0 {
		return domain.BotMessaging{}, domain.Invalid
	}
	return mutate(ctx, s, "set_bot_messaging", domain.LocalUser, "workspace", m, func(tx domain.Transaction, events *[]domain.Event) (domain.BotMessaging, error) {
		current, err := tx.BotContactRule("")
		if err != nil {
			return domain.BotMessaging{}, err
		}
		if current.Version != in.Version {
			return domain.BotMessaging{}, domain.Problem{Code: domain.Conflict, Message: "Bot 互发消息设置已变化，请刷新后重试"}
		}
		next := domain.BotContactRule{Mode: domain.ContactDeny, Version: current.Version + 1}
		if *in.Enabled {
			next.Mode = domain.ContactAllow
		}
		if err := tx.SetBotContactRule("", next); err != nil {
			return domain.BotMessaging{}, err
		}
		emit(events, domain.EventBot, domain.Scope{}, "workspace")
		return domain.BotMessaging{Enabled: *in.Enabled, Version: next.Version}, nil
	})
}

func handoffNotice(tx domain.Transaction, events *[]domain.Event, chat domain.DirectChat, parts ...directBotPart) error {
	text := botPartsText(parts)
	msg := quotedMessage(domain.Scope{ProjectID: chat.ProjectID}, domain.Platform, domain.SourcePlatform, text, domain.Message{})
	msg.DirectChatID = chat.ID
	if _, err := tx.InsertDirectMessage(msg); err != nil {
		return err
	}
	if err := recordDirectBotParts(tx, msg, parts...); err != nil {
		return err
	}
	emit(events, domain.EventDirectChat, domain.Scope{}, chat.ID)
	return nil
}

func setContactRule(tx domain.Transaction, events *[]domain.Event, c domain.DirectChat, mode domain.BotContactMode) error {
	current, err := tx.BotContactRule(c.BotID)
	if err != nil {
		return err
	}
	if mode != current.Mode {
		if err := tx.SetBotContactRule(c.BotID, domain.BotContactRule{Mode: mode, Version: current.Version + 1}); err != nil {
			return err
		}
		emit(events, domain.EventBot, domain.Scope{}, c.BotID)
	}
	var parts []directBotPart
	switch mode {
	case domain.ContactAsk:
		parts = contactParts("已记住，", c.BotID, c.BotName, " 联系其他 Bot 前会先问你")
	case domain.ContactDeny:
		parts = contactParts("已记住，", c.BotID, c.BotName, " 不会再私下联系其他 Bot")
	case domain.ContactAllow:
		parts = contactParts("已允许 ", c.BotID, c.BotName, " 按你的指令联系其他 Bot")
	}
	return handoffNotice(tx, events, c, parts...)
}

func (s *Service) directHandoffCommand(ctx context.Context, tx domain.Transaction, events *[]domain.Event, c domain.DirectChat,
	origin domain.DirectInputOrigin, in domain.DirectMessageInput, source domain.Message) (bool, error) {
	if origin != domain.DirectLocalInput || c.Branch != nil || c.Handoff || in.ReplyToMessageID != "" || len(in.AttachmentIDs) != 0 {
		return false, nil
	}
	text := strings.TrimSpace(source.Content)
	if strings.ContainsAny(source.Content, handoffBreaks) {
		return false, nil
	}
	if mode := directContactRule(text); mode != "" {
		return true, setContactRule(tx, events, c, mode)
	}
	preview, err := parseHandoff(tx, c, source)
	if errors.Is(err, handoffPlanRequired) || err == nil && preview.ID == "" && mayRequestRelay(text) && relaySource(c, source) {
		return true, s.proposeRelay(ctx, tx, events, c, source)
	}
	if err != nil || preview.ID == "" {
		return err != nil, err
	}
	h := domain.BotHandoff{SourceChatID: c.ID, SenderID: c.BotID, State: domain.HandoffPending, HandoffPreview: preview}
	return true, s.proposeHandoff(ctx, tx, events, c, h)
}

var unclearRecipient = domain.Problem{Code: domain.Invalid, Message: "无法确定收件人，未发送。请在完整 Bot 名称后加冒号，例如「@小圆：请核对名单」。"}
var withheldRequest = domain.Problem{Code: domain.Invalid, Message: "交接指令不明确，未发送。请单独写明现在要发送的内容。"}

type handoffNames interface {
	HandoffNameExtensions(string) ([]string, error)
}

func handoffParts(r handoffNames, text string) (string, string, error) {
	for _, form := range []*regexp.Regexp{handoffAddress, handoffMessage} {
		if match := form.FindStringSubmatchIndex(text); match != nil {
			name := strings.TrimSpace(text[match[2]:match[3]])
			body := strings.TrimSpace(text[match[4]:match[5]])
			return handoffAddressParts(r, name, body, text[match[2]:])
		}
	}
	rest, ok := strings.CutPrefix(text, "@")
	if !ok {
		return "", "", nil
	}
	space := strings.IndexFunc(rest, unicode.IsSpace)
	if space == 0 {
		return "", "", nil
	}
	parts := handoffSeparator.Split(rest, 2)
	if len(parts) == 2 && space > 0 && space < len(parts[0]) {
		possible := strings.TrimSpace(rest[space:])
		if discussedHandoff.MatchString(possible) {
			return "", "", nil
		}
		if withheldHandoff.MatchString(possible) {
			return "", "", withheldRequest
		}
	}
	if len(parts) == 2 {
		return handoffAddressParts(r, strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1]), rest)
	}
	if space < 0 {
		return "", "", nil
	}
	return handoffAddressParts(r, rest[:space], strings.TrimSpace(rest[space:]), rest)
}

func handoffAddressParts(r handoffNames, name, body, original string) (string, string, error) {
	if name == "" || body == "" || handoffReportedName.MatchString(name) {
		return "", "", unclearRecipient
	}
	others, err := r.HandoffNameExtensions(name)
	if err != nil {
		return "", "", err
	}
	if len(others) > 0 {
		normalize := func(s string) string {
			return strings.ToLower(strings.Join(strings.Fields(handoffNameSeparator.ReplaceAllString(s, ":")), " "))
		}
		address := normalize(original)
		for _, other := range others {
			if strings.HasPrefix(address, normalize(other)) {
				return "", "", unclearRecipient
			}
		}
	}
	return name, body, nil
}

func parseHandoff(r domain.Reader, chat domain.DirectChat, source domain.Message) (domain.HandoffPreview, error) {
	var empty domain.HandoffPreview
	if source.DirectChatID != chat.ID || source.SourceKind != domain.SourceUser || source.SenderID != chat.OwnerID || source.ReplyToMessageID != "" ||
		source.InheritedAuthor != "" || chat.Branch != nil || chat.Handoff || strings.ContainsAny(source.Content, handoffBreaks) {
		return empty, nil
	}
	text := strings.TrimSpace(source.Content)
	name, content, err := handoffParts(r, text)
	if err != nil {
		return empty, err
	}
	scope := classifyHandoff(text, content)
	if name == "" && scope == ordinaryHandoff {
		return empty, nil
	}
	if publicHandoffText(source.Content) != source.Content || publicHandoffText(content) != content {
		return empty, sensitiveHandoff
	}
	if discussedHandoff.MatchString(content) {
		return empty, nil
	}
	if scope == refusedHandoff {
		return empty, withheldRequest
	}
	if reportedBotRequest(source.Content) || reportedBotRequest(content) {
		return empty, nil
	}
	if scope == plannedHandoff {
		return empty, handoffPlanRequired
	}
	recipient, err := r.HandoffRecipient(name)
	if errors.Is(err, domain.NotFound) {
		if strings.HasPrefix(strings.TrimSpace(source.Content), "@") {
			return empty, unclearRecipient
		}
		return empty, domain.Problem{Code: domain.NotFound, Message: "没有找到这个 Bot，请核对名称"}
	}
	if err != nil {
		return empty, err
	}
	if chat.BotID == recipient.ID || recipient.WorkspaceID != chat.WorkspaceID {
		return empty, domain.Problem{Code: domain.Invalid, Message: "请选择工作区内的另一个 Bot"}
	}
	return domain.HandoffPreview{ID: source.ID, RecipientID: recipient.ID, RecipientName: recipient.Name, Content: content}, nil
}

func verifyHandoffRecipient(r domain.Reader, chat domain.DirectChat, h domain.HandoffPreview) error {
	source, err := r.DirectMessage(chat.ID, h.ID)
	if err != nil {
		return err
	}
	files, err := r.DirectMessageFiles(chat.ID, h.ID)
	if err != nil {
		return err
	}
	if len(files) != 0 {
		return staleHandoff
	}
	current, err := parseHandoff(r, chat, source)
	if err != nil && !errors.Is(err, domain.Invalid) && !errors.Is(err, domain.NotFound) {
		return err
	}
	if err != nil || current.RecipientID != h.RecipientID || current.RecipientName != h.RecipientName || current.Content != h.Content {
		return staleHandoff
	}
	return nil
}

func (s *Service) proposeHandoff(ctx context.Context, tx domain.Transaction, events *[]domain.Event, c domain.DirectChat, h domain.BotHandoff) error {
	delivery, rule, grant, err := s.handoffTarget(ctx, tx, c, h)
	if err != nil {
		return err
	}
	h.Grant = grant
	if err := tx.InsertBotHandoff(h); err != nil {
		if errors.Is(err, domain.Conflict) {
			return domain.Problem{Code: domain.Conflict, Message: "相同的交接尚未处理完，请先核对原交接。"}
		}
		return err
	}
	if rule == domain.ContactAsk {
		return handoffNotice(tx, events, c, contactParts("等待你确认是否发给 ", h.RecipientID, h.RecipientName, "")...)
	}
	return enqueueHandoff(tx, events, c, delivery, h)
}

func (s *Service) DecideHandoff(ctx context.Context, chat, id domain.ID, input domain.HandoffDecision, m domain.Mutation) (domain.HandoffReceipt, error) {
	if remote.DeviceID(ctx) != "" {
		return domain.HandoffReceipt{}, domain.Forbidden
	}
	if id == "" || (input.Action != "confirm" && input.Action != "dismiss") {
		return domain.HandoffReceipt{}, domain.Invalid
	}
	var source domain.DirectChat
	return guardedMutation(ctx, s, "decide_bot_handoff", domain.LocalUser, id, m, func(tx domain.Transaction) error {
		var err error
		source, err = s.directChat(tx, chat)
		if err != nil {
			return err
		}
		_, err = tx.BotHandoff(chat, id)
		return err
	}, func(tx domain.Transaction, events *[]domain.Event) (domain.HandoffReceipt, error) {
		var result domain.HandoffReceipt
		h, err := tx.BotHandoff(chat, id)
		if err != nil {
			return result, err
		}
		if h.State != domain.HandoffPending {
			return result, domain.Problem{Code: domain.Conflict, Message: "这次交接已经处理"}
		}
		if input.Action == "dismiss" {
			h.State = domain.HandoffDismissed
			if err := tx.AdvanceBotHandoff(h, domain.HandoffPending); err != nil {
				return result, err
			}
			return domain.HandoffReceipt{ID: id, State: h.State}, handoffNotice(tx, events, source, contactParts("已取消发给 ", h.RecipientID, publicHandoffText(h.RecipientName), " 的消息")...)
		}
		delivery, err := s.pendingHandoffTarget(ctx, tx, source, h)
		if err != nil {
			return result, err
		}
		return domain.HandoffReceipt{ID: id, State: domain.HandoffSent}, enqueueHandoff(tx, events, source, delivery, h)
	})
}

func (s *Service) pendingHandoffTarget(ctx context.Context, r domain.Reader, source domain.DirectChat, h domain.BotHandoff) (domain.DirectChat, error) {
	delivery, mode, grant, err := s.handoffTarget(ctx, r, source, h)
	if err == nil && (grant != h.Grant || mode != domain.ContactAsk) {
		return domain.DirectChat{}, staleHandoff
	}
	return delivery, err
}

func (s *Service) handoffTarget(ctx context.Context, r domain.Reader, source domain.DirectChat, h domain.BotHandoff) (domain.DirectChat, domain.BotContactMode, string, error) {
	in := domain.DirectChatInput{BotID: h.RecipientID, ProjectID: source.ProjectID, Title: "交接 · " + source.BotName + " → " + h.RecipientName}
	target, err := s.newDirectTarget(r, in)
	if err != nil {
		return domain.DirectChat{}, "", "", err
	}
	delivery := newDirectChat(in, target)
	a, err := s.admitDirectMessage(ctx, r, delivery, newID(), false)
	if err != nil {
		return domain.DirectChat{}, "", "", err
	}
	delivery.Handoff = true
	mode, grant, err := handoffGrant(r, source, h, *a)
	return delivery, mode, grant, err
}

type contactRules struct {
	Workspace domain.BotContactRule
	Sender    domain.BotContactRule
}

func readContactRules(r domain.Reader, bot domain.ID) (contactRules, error) {
	workspace, err := r.BotContactRule("")
	if err != nil {
		return contactRules{}, err
	}
	sender, err := r.BotContactRule(bot)
	return contactRules{Workspace: workspace, Sender: sender}, err
}

func (p contactRules) mode() domain.BotContactMode {
	if p.Workspace.Mode != domain.ContactAllow {
		return domain.ContactDeny
	}
	return p.Sender.Mode
}

func handoffGrant(r domain.Reader, source domain.DirectChat, h domain.BotHandoff, a directAdmission) (domain.BotContactMode, string, error) {
	if privateHandoff(h.HandoffPreview) || publicHandoffText(source.BotName) != source.BotName {
		return "", "", sensitiveHandoff
	}
	if source.ID != h.SourceChatID || source.BotID != h.SenderID || source.BotID == h.RecipientID || source.WorkspaceID != a.bot.WorkspaceID ||
		source.ProjectID != a.project.ID || source.NodeID != a.node.ID || h.RecipientID != a.bot.ID || h.RecipientName != a.bot.Name ||
		source.Branch != nil || source.ReadOnly || source.Handoff {
		return "", "", staleHandoff
	}
	if h.Grant != "" {
		if err := verifyHandoffRecipient(r, source, h.HandoffPreview); err != nil {
			return "", "", err
		}
	}
	rules, err := readContactRules(r, h.SenderID)
	if err != nil {
		return "", "", err
	}
	if rules.Workspace.Mode != domain.ContactAllow {
		return "", "", domain.Problem{Code: domain.Forbidden, Message: "工作区已关闭 Bot 间互发消息"}
	}
	if rules.mode() != domain.ContactAllow && rules.mode() != domain.ContactAsk {
		return "", "", domain.Problem{Code: domain.Forbidden, Message: "你已禁止这个 Bot 私下联系其他 Bot"}
	}
	sender, err := r.Bot(h.SenderID)
	if err != nil {
		return "", "", err
	}
	budget, err := r.BudgetConfig()
	if err != nil {
		return "", "", err
	}
	return rules.mode(), routeIdentity([]any{"full-recipient-v2", h.SourceChatID, h.ID, h.SenderID, h.RecipientID, h.Content, source.NodeID,
		source.ProjectID, a.project.RootResourceKey, sender.UpdatedAt, a.bot.UpdatedAt, a.route, a.status.Selection(),
		a.status.Capabilities, a.status.Connection.ConnectionEvidence, rules, budget.Revision}), nil
}

func enqueueHandoff(tx domain.Transaction, events *[]domain.Event, source, delivery domain.DirectChat, h domain.BotHandoff) error {
	if err := queueHandoffTurn(tx, events, source, delivery, h); err != nil {
		return err
	}
	return handoffNotice(tx, events, source, contactParts("已发消息给 ", h.RecipientID, h.RecipientName, "")...)
}

func queueHandoffTurn(tx domain.Transaction, events *[]domain.Event, source, delivery domain.DirectChat, h domain.BotHandoff) error {
	if err := tx.InsertDirectChat(delivery); err != nil {
		return err
	}
	if err := handoffNotice(tx, events, delivery, contactParts("来自 ", source.BotID, source.BotName, " 私聊的交接")...); err != nil {
		return err
	}
	input := quotedMessage(domain.Scope{ProjectID: source.ProjectID}, domain.Platform, domain.SourcePlatform, h.Content, domain.Message{})
	input.DirectChatID = delivery.ID
	input, err := tx.InsertDirectMessage(input)
	if err != nil {
		return err
	}
	h.State, h.DeliveryChatID, h.TurnID = domain.HandoffSent, delivery.ID, newID()
	if err := tx.EnqueueDirectTurn(h.TurnID, input); err != nil {
		return err
	}
	if err := tx.AdvanceBotHandoff(h, domain.HandoffPending); err != nil {
		return err
	}
	return nil
}
