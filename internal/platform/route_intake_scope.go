package platform

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

type routeTopic struct {
	ID     domain.ID
	Title  string
	Goal   string
	Policy string
}

type routeSpeaker struct {
	ID       domain.ID
	Kind     routeproposal.SpeakerKind
	Name     string
	Role     string
	ThreadID domain.ID
	Identity string
}

type routeRoot struct {
	ID       domain.ID
	Label    string
	Identity string
}

type routeTextSource struct {
	ID       domain.ID
	Text     string
	Revision int64
}

type routeSnapshot struct {
	Project         routeproposal.Project
	ProjectRoot     string
	ChannelPolicy   string
	TimelinePolicy  string
	ExplicitThread  domain.ID
	Quote           domain.Message
	QuoteRevision   int64
	GrantGeneration [2]int64
	Recipients      []domain.ID
	Topics          []routeTopic
	Speakers        []routeSpeaker
	Roots           []routeRoot
	TextThread      domain.ID
	TextSources     []routeTextSource
}

func routeIdentity(input any) string {
	data, _ := json.Marshal(input)
	return hash(string(data))
}

func loadRouteQuote(r domain.Reader, scope domain.Scope, id domain.ID) (domain.Message, error) {
	if id == "" {
		return domain.Message{}, nil
	}
	m, err := r.Message(scope, id)
	if err != nil {
		return domain.Message{}, err
	}
	return m, nil
}

func (s *Service) routeSnapshot(r domain.Reader, scope domain.Scope, in domain.MessageInput) (snap routeSnapshot, err error) {
	channel := domain.Scope{ProjectID: scope.ProjectID, ChannelID: scope.ChannelID}
	if _, err := r.Channel(channel); err != nil {
		return snap, err
	}
	project, err := r.Project(channel.ProjectID)
	if err != nil {
		return snap, err
	}
	p, err := policy(r, channel)
	if err != nil {
		return snap, err
	}
	snap.Project = routeproposal.Project{Name: clipRouteText(project.Name, 0, 120)}
	snap.ProjectRoot = routeIdentity([2]string{project.RootPath, string(project.NodeID)})
	if project.RootPath != "" {
		snap.Project.DefaultRootLabel = "当前项目目录"
	}
	snap.ChannelPolicy = routeIdentity(p)
	timeline, err := r.ThreadByKey(channel, "channel")
	if err != nil && !errors.Is(err, domain.NotFound) {
		return snap, err
	}
	if err == nil {
		ts := channel
		ts.ThreadID = timeline.ID
		tp, err := policy(r, ts)
		if err != nil {
			return snap, err
		}
		snap.TimelinePolicy = routeIdentity(tp)
	}
	snap.ExplicitThread = scope.ThreadID
	if in.ThreadID != "" {
		if snap.ExplicitThread != "" && snap.ExplicitThread != in.ThreadID {
			return snap, domain.Forbidden
		}
		snap.ExplicitThread = in.ThreadID
	}
	snap.Quote, err = loadRouteQuote(r, scope, in.ReplyToMessageID)
	if err != nil {
		return snap, err
	}
	if snap.Quote.ID != "" {
		snap.Quote.Content = clipRouteText(snap.Quote.Content, routeproposal.MaxQuoteBytes, 0)
		snap.Quote.Route = nil
		snap.QuoteRevision, err = r.MessageRouteCorrectionRevision(channel, snap.Quote.ID)
		if err != nil {
			return snap, err
		}
	}
	snap.GrantGeneration, err = r.MessageRouteGrantGeneration(channel)
	if err != nil {
		return snap, err
	}
	candidateScope := channel
	candidateScope.ThreadID = snap.ExplicitThread
	if candidateScope.ThreadID == "" {
		candidateScope.ThreadID = snap.Quote.EffectiveThreadID
	}
	textScope := candidateScope
	if textScope.ThreadID == "" {
		textScope.ThreadID = timeline.ID
	}
	if err := snap.loadTextSources(r, textScope); err != nil {
		return snap, err
	}
	snap.Recipients, err = routeTrustedRecipients(r, candidateScope, in.RecipientMemberIDs, snap.Quote)
	if err != nil {
		return snap, err
	}
	mandatory := []domain.ID{snap.ExplicitThread, snap.Quote.EffectiveThreadID}
	for i, id := range mandatory {
		if id == "" || slices.Contains(mandatory[:i], id) {
			continue
		}
		t, err := r.Thread(channel, id)
		if err != nil {
			return snap, err
		}
		ts := channel
		ts.ThreadID = id
		facts, err := r.ThreadState(ts, "")
		if err != nil {
			return snap, err
		}
		var goal string
		for _, f := range facts {
			if f.Kind == domain.ThreadGoal {
				goal = f.Content
				break
			}
		}
		if err := snap.addTopic(r, channel, t, goal); err != nil {
			return snap, err
		}
	}
	if snap.ExplicitThread == "" {
		topics, err := r.TopicCandidates(channel, domain.PageQuery{Limit: routeproposal.MaxTopicCandidates})
		if err != nil {
			return snap, err
		}
		for _, c := range topics.Items {
			if len(snap.Topics) >= routeproposal.MaxTopicCandidates {
				break
			}
			if slices.ContainsFunc(snap.Topics, func(t routeTopic) bool { return t.ID == c.ThreadID }) {
				continue
			}
			t, err := r.Thread(channel, c.ThreadID)
			if err != nil {
				return snap, err
			}
			if err := snap.addTopic(r, channel, t, c.Goal); err != nil {
				return snap, err
			}
		}
	}
	if err := s.loadRouteSpeakers(r, channel, project, p, &snap); err != nil {
		return snap, err
	}
	grants, err := r.Grants(channel, domain.PageQuery{Limit: 40})
	if err != nil {
		return snap, err
	}
	for _, g := range grants.Items {
		if g.Status != domain.GrantActive || g.NodeID != project.NodeID {
			continue
		}
		snap.Roots = append(snap.Roots, routeRoot{ID: g.ID, Label: clipRouteText(filepath.Base(g.ResolvedRoot), 0, 120), Identity: routeIdentity(g)})
		if len(snap.Roots) == routeproposal.MaxRootCandidates {
			break
		}
	}
	for len(snap.TextSources) != 0 {
		if _, err := snap.modelRequest(in.Content); !errors.Is(err, routeproposal.ErrInputTooLarge) {
			break
		}
		snap.TextSources = snap.TextSources[:len(snap.TextSources)-1]
	}
	return snap, nil
}

func (snap *routeSnapshot) loadTextSources(r domain.Reader, scope domain.Scope) error {
	if scope.ThreadID == "" {
		return nil
	}
	snap.TextThread = scope.ThreadID
	appendSource := func(m domain.Message) error {
		if !localRouteTextInScope(scope, m) || slices.ContainsFunc(snap.TextSources, func(s routeTextSource) bool { return s.ID == m.ID }) {
			return nil
		}
		text := clipRouteText(m.Content, routeproposal.MaxTextSourceBytes, 0)
		if text == "" {
			return nil
		}
		revision, err := r.MessageRouteCorrectionRevision(scope, m.ID)
		if err != nil {
			return err
		}
		snap.TextSources = append(snap.TextSources, routeTextSource{ID: m.ID, Text: text, Revision: revision})
		return nil
	}
	if err := appendSource(snap.Quote); err != nil {
		return err
	}
	page, err := r.History(scope, domain.HistoryQuery{PageQuery: domain.PageQuery{Limit: 24}})
	if err != nil {
		return err
	}
	for _, m := range page.Items {
		if len(snap.TextSources) == routeproposal.MaxTextSources {
			break
		}
		if err := appendSource(m); err != nil {
			return err
		}
	}
	return nil
}

func (snap *routeSnapshot) addTopic(r domain.Reader, channel domain.Scope, t domain.Thread, goal string) error {
	channel.ThreadID = t.ID
	p, err := policy(r, channel)
	if err != nil {
		return err
	}
	fence := routeIdentity(struct {
		Thread domain.Thread
		Policy domain.Policy
	}{t, p})
	snap.Topics = append(snap.Topics, routeTopic{ID: t.ID, Title: clipRouteText(t.Title, 0, 120), Goal: clipRouteText(goal, 0, 400), Policy: fence})
	return nil
}

func (s *Service) loadRouteSpeakers(r domain.Reader, channel domain.Scope, project domain.Project, p domain.Policy, snap *routeSnapshot) error {
	node, err := s.executionNode(project.NodeID)
	if err != nil {
		return nil
	}
	members, err := r.Members(channel, domain.PageQuery{Limit: 48})
	if err != nil {
		return err
	}
	appendMember := func(m domain.Member, explicit bool) {
		if len(snap.Speakers) == routeproposal.MaxSpeakerCandidates || slices.ContainsFunc(snap.Speakers, func(c routeSpeaker) bool { return c.ID == m.ID }) {
			return
		}
		if m.TaskID != "" || m.Status != domain.MemberActive || (m.ThreadID != "" &&
			!slices.ContainsFunc(snap.Topics, func(t routeTopic) bool { return t.ID == m.ThreadID })) {
			return
		}
		status := s.nodeProviderStatus(node, m.ProviderID)
		if !explicit && !canScheduleMemberOn(node.Transport, status, m.Model) {
			return
		}
		snap.Speakers = append(snap.Speakers, routeSpeaker{ID: m.ID, Kind: routeproposal.MemberSpeaker, Name: clipRouteText(m.Name, 0, 120),
			Role: clipRouteText(m.Role, 0, 400), ThreadID: m.ThreadID, Identity: routeIdentity(struct {
				Member   domain.Member
				Provider domain.ProviderSelection
			}{m, status.Selection()})})
	}
	for _, id := range snap.Recipients {
		m, err := r.Member(channel, id)
		if err != nil {
			return err
		}
		appendMember(m, true)
	}
	for _, m := range members.Items {
		appendMember(m, false)
	}
	if len(snap.Speakers) == routeproposal.MaxSpeakerCandidates || (p.ID != "" && (!p.Enabled || !p.AllowZeroMemberPreset)) {
		return nil
	}
	profiles, err := r.Profiles(domain.PageQuery{Limit: 40})
	if err != nil {
		return err
	}
	for _, profile := range profiles.Items {
		_, toolsUsable := profileTools(profile)
		status := s.nodeProviderStatus(node, profile.ProviderID)
		if profile.WorkspaceID != project.WorkspaceID || profile.ArchivedAt != nil || len(profile.PermissionRequirements) != 0 || !toolsUsable ||
			!readyProvider(status) {
			continue
		}
		snap.Speakers = append(snap.Speakers, routeSpeaker{ID: profile.ID, Kind: routeproposal.ProfileSpeaker, Name: clipRouteText(profile.Name, 0, 120),
			Role: clipRouteText(profile.Role, 0, 400), Identity: routeIdentity(struct {
				Profile  domain.AgentProfile
				Provider domain.ProviderSelection
			}{profile, status.Selection()})})
		if len(snap.Speakers) == routeproposal.MaxSpeakerCandidates {
			break
		}
	}
	return nil
}

func routeTrustedRecipients(r domain.Reader, scope domain.Scope, ids []domain.ID, quote domain.Message) ([]domain.ID, error) {
	out := []domain.ID{}
	for _, id := range ids {
		if id == "" {
			return nil, domain.Invalid
		}
		if slices.Contains(out, id) {
			continue
		}
		m, err := r.Member(scope, id)
		if err != nil {
			return nil, err
		}
		if m.Status != domain.MemberActive || m.TaskID != "" {
			return nil, domain.Conflict
		}
		out = append(out, m.ID)
	}
	if len(out) == 0 && quote.SourceKind == domain.SourceMember {
		m, err := r.Member(scope, quote.SenderID)
		if err != nil && !errors.Is(err, domain.NotFound) {
			return nil, err
		}
		if err == nil && m.Status == domain.MemberActive && m.TaskID == "" {
			out = append(out, m.ID)
		}
	}
	return out, nil
}

func (snap routeSnapshot) modelRequest(content string) (routeproposal.Request, error) {
	in := routeproposal.Input{Message: content, Project: snap.Project}
	for _, t := range snap.Topics {
		in.Topics = append(in.Topics, routeproposal.TopicCandidate{ID: t.ID, Title: t.Title, Goal: t.Goal})
	}
	for _, speaker := range snap.Speakers {
		in.Speakers = append(in.Speakers, routeproposal.SpeakerCandidate{ID: speaker.ID, Kind: speaker.Kind, Name: speaker.Name, Role: speaker.Role})
	}
	for _, root := range snap.Roots {
		in.Roots = append(in.Roots, routeproposal.RootCandidate{ID: root.ID, Label: root.Label})
	}
	for _, source := range snap.TextSources {
		in.TextSources = append(in.TextSources, routeproposal.TextSourceCandidate{ID: source.ID, Text: source.Text})
	}
	if snap.Quote.ID != "" {
		in.Quote = &routeproposal.Quote{ThreadID: snap.Quote.EffectiveThreadID, Message: snap.Quote.Content}
	}
	return routeproposal.Build(in)
}

func clipRouteText(text string, maxBytes, maxRunes int) string {
	text = strings.TrimSpace(text)
	if maxRunes > 0 {
		runes := []rune(text)
		text = string(runes[:min(len(runes), maxRunes)])
	}
	if maxBytes > 0 && len(text) > maxBytes {
		text = text[:maxBytes]
		for !utf8.ValidString(text) {
			text = text[:len(text)-1]
		}
	}
	return strings.TrimSpace(text)
}
