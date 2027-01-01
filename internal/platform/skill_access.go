package platform

import (
	"context"
	"slices"

	"agentworkspace/internal/domain"
)

var changedSkill = domain.Problem{Code: domain.PreconditionFailed, Message: "技能或使用范围已变化，请重新打开技能核对。"}

func (s *Service) InstalledSkills(ctx context.Context, search string, q domain.PageQuery) (domain.Page[domain.SkillSnapshot], error) {
	return view(ctx, s, func(r domain.Reader) (domain.Page[domain.SkillSnapshot], error) {
		page, err := r.InstalledSkills(search, q)
		for i := range page.Items {
			skill := &page.Items[i]
			skill.Content, skill.Resources, skill.Tools = "", nil, nil
		}
		return page, err
	})
}

func skillAllowed(skill domain.SkillSnapshot, bot domain.ID) bool {
	a := skill.Access
	return a == nil || !a.Disabled && !a.Removed && (len(a.BotIDs) == 0 || slices.Contains(a.BotIDs, bot))
}

func (s *Service) SetSkillAccess(ctx context.Context, id domain.ID, in domain.SkillAccessInput, m domain.Mutation) (domain.SkillSnapshot, error) {
	var empty domain.SkillSnapshot
	if id == "" || in.Version == nil || *in.Version < 0 || (in.Action == "limit") != (len(in.BotIDs) > 0) {
		return empty, domain.Invalid
	}
	return mutate(ctx, s, "skill_access", domain.LocalUser, id, m, func(tx domain.Transaction, events *[]domain.Event) (domain.SkillSnapshot, error) {
		record, err := tx.Skill(domain.Scope{}, id)
		if err != nil {
			return empty, err
		}
		head, err := tx.SkillSourceLatest(domain.Scope{}, record.Source, record.SourceURI)
		if err != nil {
			return empty, err
		}
		var next domain.SkillAccess
		if record.Access != nil {
			next = *record.Access
		}
		if record.ProjectID != "" || record.ChannelID != "" || head.ID != id || *in.Version != next.Version || next.Removed != (in.Action == "restore") {
			return empty, changedSkill
		}
		switch in.Action {
		case "enable", "disable":
			next.Disabled = in.Action == "disable"
		case "all":
			next.BotIDs = nil
		case "limit":
			for i, bot := range in.BotIDs {
				if bot == "" || slices.Contains(in.BotIDs[:i], bot) {
					return empty, domain.Invalid
				}
				if _, err := tx.Bot(bot); err != nil {
					return empty, err
				}
			}
			next.BotIDs = in.BotIDs
		case "remove", "restore":
			if record.Source != domain.UserSkill || record.LocalWatch != "" {
				return empty, domain.Forbidden
			}
			next.Removed = in.Action == "remove"
		default:
			return empty, domain.Invalid
		}
		next.Version++
		if err := tx.SaveSkillAccess(record, next); err != nil {
			return empty, err
		}
		emit(events, domain.EventSkill, domain.Scope{}, id)
		record.Access = &next
		record.Content = ""
		return record, nil
	})
}
