package platform

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"

	"agentworkspace/internal/domain"
)

var memoryQuestion = regexp.MustCompile(`(?i)^(?:(?:请|能否)?(?:告诉我|列出|列一下|看一下|看看)?(?:你|你们)?(?:这次|这轮|本轮|本次|上次|上一轮|刚才|刚刚)?(?:回答|回复)?(?:时|中)?(?:调用|使用|参考|用到|读取|引用|用了|用)?(?:了|过|的)?(?:哪些|什么|的)?记忆(?:条目|内容)?(?:吗|呢)?|what memor(?:y|ies) did you use(?: this time)?)$`)

const memoryRequestPrefix = `(?:请|麻烦)?你?(?:帮我|替我)?`
const memorySeparators = `[\s:：,，]*`

var memoryAdd = regexp.MustCompile(`(?i)^(?:` + memoryRequestPrefix + `(?:(?:保密|私下)` + memorySeparators + `)?(?:记住|记下|新增记忆|添加记忆|保存记忆)(?:并保密|并且保密)?|remember(?: that)?\s+)` + memorySeparators + `(.+)$`)
var memoryEdit = regexp.MustCompile(`(?i)^(?:` + memoryRequestPrefix + `(?:(?:把|将)(?:这条|我的)?记忆(?:里的|中的|里|中)?|(?:修改|更新|更改)(?:我的)?记忆)` + memorySeparators + `(.+?)(?:修改为|更新为|换成|改成|改为|变成|改到|设为|设成|→|->)|change memory (.+?) to )(.+)$`)
var memoryForget = regexp.MustCompile(`(?i)^(?:` + memoryRequestPrefix + `(?:忘掉|忘记|遗忘|删除记忆|移除记忆)|forget\s+)` + memorySeparators + `(.+)$`)
var memoryPrivate = regexp.MustCompile(`(?i)(?:保密|仅私聊|仅限私聊|只在私聊|不要(?:在群|告诉|分享|公开|转发)|别(?:在群|告诉|分享|公开|转发)|keep (?:it|this) private)`)
var privateSuffix = regexp.MustCompile(`(?i)[,，。；;]\s*(?:请|要)?(?:保密|仅私聊|仅限私聊|不要(?:告诉别人|告诉其他\s*Bot|分享给其他\s*Bot|公开|转发)|keep (?:it|this) private)$`)

type memoryDirective struct {
	action          domain.DirectMemoryAction
	search, content string
	private         bool
}

func parseMemoryDirective(text string) memoryDirective {
	text = strings.TrimSpace(text)
	if len(text) > domain.MaxBotDocumentBytes || strings.ContainsAny(text, "\n\r\x00") || directContactRule(text) != "" {
		return memoryDirective{}
	}
	if memoryQuestion.MatchString(strings.TrimRight(text, "。？！.!?")) {
		return memoryDirective{action: domain.MemoryReferences}
	}
	if strings.HasSuffix(text, "?") || strings.HasSuffix(text, "？") {
		return memoryDirective{}
	}
	text = strings.TrimRight(text, "。！")
	clean := func(s string) string { return strings.TrimSpace(privateSuffix.ReplaceAllString(s, "")) }
	if match := memoryAdd.FindStringSubmatch(text); match != nil {
		content := clean(match[1])
		if content != "" && !hasMemoryMarker(content) {
			return memoryDirective{action: domain.MemoryAdd, content: content, private: memoryPrivate.MatchString(text)}
		}
	}
	if parts := memoryEdit.FindStringSubmatch(text); parts != nil {
		search, content := memorySearch(parts[1]+parts[2]), clean(parts[3])
		if search == "" || content == "" || hasMemoryMarker(content) {
			return memoryDirective{}
		}
		if content == "保密" || content == "仅限私聊" || content == "仅私聊" {
			return memoryDirective{action: domain.MemoryProtect, search: search, private: true}
		}
		return memoryDirective{action: domain.MemoryEdit, search: search, content: content, private: memoryPrivate.MatchString(text)}
	}
	if match := memoryForget.FindStringSubmatch(text); match != nil {
		search := memorySearch(match[1])
		if search != "" {
			return memoryDirective{action: domain.MemoryRemove, search: search}
		}
	}
	return memoryDirective{}
}

func memorySearch(text string) string {
	text = strings.TrimSpace(text)
	if strings.HasPrefix(text, "关于") && strings.HasSuffix(text, "的记忆") {
		text = strings.TrimSuffix(strings.TrimPrefix(text, "关于"), "的记忆")
	}
	return strings.ToLower(strings.Trim(text, " “”「」\""))
}

func (r botSessionReference) key() domain.MemoryReferenceKey {
	return domain.MemoryReferenceKey{Kind: r.Kind, ItemID: r.ItemID, Revision: r.SourceRevision}
}

func (s *Service) directMemoryChat(ctx context.Context, chat domain.ID) (domain.DirectChat, error) {
	return view(ctx, s, func(r domain.Reader) (domain.DirectChat, error) {
		c, err := s.directChat(r, chat)
		if err == nil && c.ProjectID != "" {
			err = requireActiveScope(r, domain.Scope{ProjectID: c.ProjectID})
		}
		return c, err
	})
}

func (s *Service) directMemoryReferences(ctx context.Context, c domain.DirectChat, reply domain.ID) (domain.DirectMemoryPreview, error) {
	ref := directRef(c)
	docs := s.checkBotDocuments(ctx, ref)
	return view(ctx, s, func(r domain.Reader) (domain.DirectMemoryPreview, error) {
		out := domain.DirectMemoryPreview{ChatID: c.ID, BotID: c.BotID, Action: domain.MemoryReferences}
		record, err := r.DirectMemoryRecord(c.ID, reply)
		if reply == "" && errors.Is(err, domain.NotFound) {
			return out, nil
		}
		if err != nil {
			return domain.DirectMemoryPreview{}, err
		}
		out.ReplyID = record.ReplyID
		current := make(map[domain.MemoryReferenceKey]domain.DirectMemoryReference)
		for _, item := range docs.references(r, ref, domain.Scope{ProjectID: c.ProjectID}, now()) {
			key := item.key()
			current[key] = domain.DirectMemoryReference{MemoryReferenceKey: key, Content: item.Content, ExpiresAt: item.ExpiresAt}
		}
		for _, key := range record.References {
			if source, ok := current[key]; ok {
				out.References = append(out.References, source)
			} else {
				out.Hidden++
			}
		}
		return out, nil
	})
}

func directMemoryPreview(c domain.DirectChat, text string, d memoryDirective, memory domain.BotMemory) (domain.DirectMemoryPreview, error) {
	var out domain.DirectMemoryPreview
	if memory.Conflict || memory.BotID != c.BotID {
		return out, documentConflict
	}
	out = domain.DirectMemoryPreview{ChatID: c.ID, BotID: c.BotID, Action: d.action, BaseRevision: memory.Revision,
		Content: d.content, ProjectID: c.ProjectID, Private: d.private}
	if d.search != "" {
		for _, item := range memory.Items {
			if item.Issue != "" || item.Revoked || item.ChannelID != "" || item.ProjectID != "" && item.ProjectID != c.ProjectID ||
				!strings.Contains(strings.ToLower(item.Content), d.search) {
				continue
			}
			out.Matches = append(out.Matches, domain.DirectMemoryMatch{ID: item.ID, Content: item.Content, ProjectID: item.ProjectID,
				ExpiresAt: item.ExpiresAt, Private: item.Private})
		}
	}
	payload, err := json.Marshal(out)
	if err != nil {
		return domain.DirectMemoryPreview{}, err
	}
	out.PreviewID = hash(text + "\n" + string(payload))
	return out, nil
}

func (s *Service) PreviewDirectMemory(ctx context.Context, chat domain.ID, in domain.DirectMemoryInput) (domain.DirectMemoryPreview, error) {
	s.workspaceAdmission.RLock()
	defer s.workspaceAdmission.RUnlock()
	c, err := s.directMemoryChat(ctx, chat)
	if err != nil {
		return domain.DirectMemoryPreview{}, err
	}
	d := parseMemoryDirective(in.Content)
	if d.action == "" {
		return domain.DirectMemoryPreview{ChatID: c.ID, BotID: c.BotID, Action: domain.MemoryPass}, nil
	}
	if d.action == domain.MemoryReferences {
		return s.directMemoryReferences(ctx, c, in.ReplyID)
	}
	if in.ReplyID != "" {
		return domain.DirectMemoryPreview{}, domain.Invalid
	}
	mem, err := s.BotMemory(ctx, c.BotID)
	if err != nil {
		return domain.DirectMemoryPreview{}, err
	}
	return directMemoryPreview(c, in.Content, d, mem)
}

func (s *Service) ApplyDirectMemory(ctx context.Context, chat domain.ID, in domain.DirectMemoryConfirmation, m domain.Mutation) (domain.DirectMemoryReceipt, error) {
	var receipt domain.DirectMemoryReceipt
	d := parseMemoryDirective(in.Content)
	if d.action == "" || d.action == domain.MemoryReferences || in.BaseRevision == "" || in.PreviewID == "" || (d.action == domain.MemoryAdd) != (in.ID == "") {
		return receipt, domain.Invalid
	}
	s.workspaceAdmission.RLock()
	defer s.workspaceAdmission.RUnlock()
	c, err := s.directMemoryChat(ctx, chat)
	if err != nil {
		return receipt, err
	}
	preview, err := view(ctx, s, func(r domain.Reader) (domain.DirectMemoryPreview, error) {
		doc, err := r.BotDocumentVersion(domain.BotDocumentKey{BotID: c.BotID, Kind: domain.MemoryDocument}, in.BaseRevision)
		if err != nil {
			return domain.DirectMemoryPreview{}, err
		}
		memory, err := memoryForDocument(r, doc, now())
		if err != nil {
			return domain.DirectMemoryPreview{}, err
		}
		return directMemoryPreview(c, in.Content, d, memory)
	})
	if err != nil {
		return receipt, err
	}
	if preview.PreviewID != in.PreviewID {
		return receipt, documentChanged
	}
	a := domain.MemoryAction{BaseRevision: in.BaseRevision, ID: in.ID, Action: "save", Content: d.content, ProjectID: c.ProjectID}
	if in.ID != "" {
		var match *domain.DirectMemoryMatch
		for i := range preview.Matches {
			if preview.Matches[i].ID == in.ID {
				match = &preview.Matches[i]
				break
			}
		}
		if match == nil {
			return receipt, domain.Forbidden
		}
		a.ProjectID, a.ExpiresAt = match.ProjectID, match.ExpiresAt
		if d.action == domain.MemoryProtect {
			a.Content = match.Content
		}
	}
	if d.action == domain.MemoryRemove {
		a.Action, a.ProjectID, a.ExpiresAt = "remove", "", nil
	} else if d.private {
		a.Private = &d.private
	}
	updated, err := s.ApplyMemoryAction(ctx, c.BotID, a, m)
	if err != nil {
		return receipt, err
	}
	if a.Action == "save" && !slices.ContainsFunc(updated.Items, func(item domain.MemoryItem) bool {
		return item.SourceRevision == updated.Revision && item.Issue == "" && !item.Revoked
	}) {
		return receipt, domain.Problem{Code: domain.Conflict, Message: "记忆已写入但暂未生效，请在 Bot 文档中核对"}
	}
	receipt = domain.DirectMemoryReceipt{ChatID: c.ID, BotID: c.BotID, Action: d.action, ID: in.ID,
		PreviewID: in.PreviewID, Revision: updated.Revision}
	return receipt, nil
}
