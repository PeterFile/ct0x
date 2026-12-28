package platform

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"agentworkspace/internal/domain"
)

type channelAdministrator struct {
	id        domain.ID
	policy    domain.ID
	route     domain.ExecutionRoute
	selection domain.ProviderSelection
}

func (s *Service) namingAdministrator(r domain.Reader, scope domain.Scope) (channelAdministrator, error) {
	claimed, err := r.ChannelNamingClaimed(scope.ChannelID)
	if err != nil || !claimed {
		return channelAdministrator{}, domain.PreconditionFailed
	}
	setup, err := s.channelSetup(r, scope)
	if err != nil || setup.node.ID != s.defaultNode || setup.channel.DefaultChatMemberID == "" {
		return channelAdministrator{}, domain.PreconditionFailed
	}
	member, err := r.Member(scope, setup.channel.DefaultChatMemberID)
	if err != nil || !s.eligibleChatMember(setup.node, setup.policy, member) {
		return channelAdministrator{}, domain.PreconditionFailed
	}
	route, err := s.executionRoute(r, setup.node, member)
	if err != nil || route.AccountID != "" {
		return channelAdministrator{}, domain.PreconditionFailed
	}
	if limited, err := s.routeUnavailable(r, route, "", now(), true); err != nil || limited {
		return channelAdministrator{}, domain.PreconditionFailed
	}
	return channelAdministrator{id: member.ID, policy: setup.policy.ID, route: route, selection: s.providerStatus(route.ProviderID).Selection()}, nil
}

func (s *Service) nameChannels(ctx context.Context) {
	for ctx.Err() == nil {
		discussion, err := view(ctx, s, func(r domain.Reader) (domain.ChannelDiscussion, error) {
			return r.NextChannelDiscussion()
		})
		if err == nil {
			err = s.updateRecords(ctx, func(tx domain.Transaction, _ *[]domain.Event) error {
				return tx.ClaimChannelNaming(discussion.ChannelID)
			})
		}
		if errors.Is(err, domain.PreconditionFailed) {
			continue
		}
		if err != nil {
			select {
			case <-ctx.Done():
				return
			case <-s.namingWake:
				continue
			}
		}
		if s.nameChannel(ctx, discussion) != nil {
			_ = s.updateRecords(ctx, func(tx domain.Transaction, _ *[]domain.Event) error {
				return tx.FailChannelNaming(discussion.ChannelID)
			})
		}
	}
}

func (s *Service) nameChannel(ctx context.Context, d domain.ChannelDiscussion) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	admin, err := view(ctx, s, func(r domain.Reader) (channelAdministrator, error) {
		return s.namingAdministrator(r, d.Scope)
	})
	if err != nil {
		return err
	}
	check := func(r domain.Reader) error {
		current, err := s.namingAdministrator(r, d.Scope)
		if err != nil || current != admin {
			return domain.PreconditionFailed
		}
		return nil
	}
	d.Question, d.Reply = inspectionText(d.Question, 600), inspectionText(d.Reply, 600)
	title, err := s.cfg.ChannelNamer.NameChannel(ctx, domain.ChannelNamingRequest{
		ChannelDiscussion: d, AdministratorID: admin.id, Route: admin.route,
		Bind: func(event domain.ProviderEvent) error {
			if event.Selection.ID != admin.route.ProviderID || event.Selection.Bound() && event.Selection != admin.selection {
				return domain.PreconditionFailed
			}
			return s.read(ctx, check)
		},
	})
	if err != nil || ctx.Err() != nil || !validChannelTitle(title) {
		return domain.Unavailable
	}
	return s.update(ctx, func(tx domain.Transaction, events *[]domain.Event) error {
		if err := check(tx); err != nil {
			return err
		}
		channel, err := tx.Channel(d.Scope)
		if err != nil {
			return err
		}
		if err := tx.ClearChannelNaming(channel.ID); err != nil {
			return err
		}
		channel.Name, channel.LookupName = title, ""
		if err := tx.SaveChannelMetadata(channel); err != nil {
			return err
		}
		emit(events, domain.EventChannel, d.Scope, channel.ID)
		return tx.InsertAudit(domain.AuditEvent{ID: newID(), Scope: d.Scope, ActorID: admin.id,
			Type: "channel_named", EntityType: "channel", EntityID: channel.ID, CreatedAt: now(),
			Payload: auditPayload(map[string]string{"name": title})})
	})
}

func validChannelTitle(title string) bool {
	if title == "" || title == "新频道" || strings.ContainsRune(title, utf8.RuneError) || !utf8.ValidString(title) ||
		utf8.RuneCountInString(title) > 24 || inspectionText(title, 24) != title {
		return false
	}
	return strings.IndexFunc(title, func(r rune) bool {
		return unicode.IsLetter(r) || unicode.IsDigit(r)
	}) >= 0
}
