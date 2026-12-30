package platform

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"unicode/utf8"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

type routeTask struct {
	ID       domain.ID
	Title    string
	Goal     string
	Revision int64
	Status   domain.TaskStatus
}

type routeSpeaker struct {
	ID       domain.ID
	Kind     routeproposal.SpeakerKind
	Name     string
	Role     string
	Identity string
}

type routeTextSource struct {
	ID   domain.ID
	Text string
}

type routeContextSource struct {
	ID   domain.ID
	Kind domain.SourceKind
	Text string
}

type routeSnapshot struct {
	Project       routeproposal.Project
	ProjectRoot   string
	PolicyID      domain.ID
	PolicyVersion int64
	DefaultMember domain.ID
	Quote         domain.Message
	Tasks         []routeTask
	Speakers      []routeSpeaker
	CanAutoCreate bool `json:",omitempty"`
	TextSources   []routeTextSource
	RecentContext []routeContextSource
}

func (snap routeSnapshot) hasTarget() bool {
	return len(snap.Speakers) != 0 || len(snap.Tasks) != 0 || snap.CanAutoCreate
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
		return m, err
	}
	if m.Background {
		return domain.Message{}, domain.NotFound
	}
	return m, nil
}

func (s *Service) routeSnapshot(r domain.Reader, source domain.Message, setup chatRouteSetup) (snap routeSnapshot, err error) {
	project, p := setup.project, setup.policy
	snap.Project = routeproposal.Project{Name: clipRouteText(project.Name, 0, 120)}
	snap.ProjectRoot = routeIdentity([2]string{project.RootPath, string(project.NodeID)})
	snap.PolicyID, snap.PolicyVersion = p.ID, p.Revision
	snap.DefaultMember = setup.channel.DefaultChatMemberID
	snap.Quote = setup.quote
	textSource := setup.quote
	snap.Quote.Content = clipRouteText(snap.Quote.Content, routeproposal.MaxQuoteBytes, 0)
	snap.Quote.Route = nil
	snap.Speakers, snap.CanAutoCreate, err = s.routeSpeakerCandidates(r, setup)
	if err != nil {
		return snap, err
	}
	tasks, err := r.ActiveTasks(source.Scope)
	if err != nil {
		return snap, err
	}
	onlyTasks := len(snap.Speakers) == 0 && !snap.CanAutoCreate
	for _, task := range tasks {
		if onlyTasks && (task.Status != domain.TaskOpen || task.AssigneeMemberID == "") {
			continue
		}
		snap.Tasks = append(snap.Tasks, routeTask{ID: task.ID, Title: clipRouteText(task.Title, 0, 120),
			Goal: clipRouteText(task.Description, 0, 400), Revision: task.Revision, Status: task.Status})
	}
	if !snap.hasTarget() {
		return snap, nil
	}
	snap.Tasks = rankCandidates(snap.Tasks, routeproposal.MaxTaskCandidates, func(t routeTask) int {
		if t.ID == source.TaskID || t.ID == setup.quote.TaskID {
			return 8
		}
		return candidateScore(source.Content, t.ID, t.Title, t.Goal)
	})
	snap.Speakers = rankCandidates(snap.Speakers, routeproposal.MaxSpeakerCandidates, func(m routeSpeaker) int {
		return candidateScore(source.Content, m.ID, m.Name, m.Role)
	})
	return snap, snap.loadRecentContext(r, source, textSource)
}

func candidateScore(content string, id domain.ID, label, hint string) int {
	content = strings.ToLower(content)
	label, hint = strings.ToLower(label), strings.ToLower(hint)
	score := 0
	switch {
	case strings.Contains(content, strings.ToLower(string(id))):
		score += 4
	case label != "" && strings.Contains(content, label):
		score += 3
	}
	for _, term := range strings.FieldsFunc(content, func(r rune) bool {
		return strings.ContainsRune(" \t\r\n，。；、：,.;:？！?!", r)
	}) {
		if utf8.RuneCountInString(term) >= 2 && (strings.Contains(label, term) || strings.Contains(hint, term)) {
			return score + 1
		}
	}
	return score
}

func rankCandidates[T any](values []T, maximum int, score func(T) int) []T {
	if len(values) <= maximum {
		return values
	}
	slices.SortStableFunc(values, func(a, b T) int { return score(b) - score(a) })
	return values[:8]
}

func (s *Service) routeSpeakerCandidates(r domain.Reader, setup chatRouteSetup) ([]routeSpeaker, bool, error) {
	scope, p, node := setup.channelScope(), setup.policy, setup.node
	var speakers []routeSpeaker
	count := 0
	for q := (domain.PageQuery{Limit: 100}); ; {
		page, err := r.Members(scope, q)
		if err != nil {
			return nil, false, err
		}
		count += len(page.Items)
		for _, m := range page.Items {
			if !s.eligibleChatMember(node, p, m) {
				continue
			}
			status := s.nodeProviderStatus(node, m.ProviderID)
			name, role := routeMemberCard(m)
			speakers = append(speakers, routeSpeaker{ID: m.ID, Kind: routeproposal.MemberSpeaker, Name: name,
				Role: role, Identity: routeIdentity([2]any{m, status.Selection()})})
		}
		if page.NextCursor == "" {
			break
		}
		q.Before = page.NextCursor
	}
	if len(speakers) != 0 {
		return speakers, false, nil
	}
	canAdd, err := canAddChatMember(r, setup, count)
	if err != nil || !canAdd {
		return nil, false, err
	}
	canCreate := s.canCreateZeroMember(setup)
	if !allowPresetJoin(p) {
		return nil, canCreate, nil
	}
	for q := (domain.PageQuery{Limit: 100}); ; {
		page, err := r.Profiles(q)
		if err != nil {
			return nil, false, err
		}
		for _, profile := range page.Items {
			if !s.eligibleChatProfile(setup, profile) {
				continue
			}
			status := s.nodeProviderStatus(node, profile.ProviderID)
			speakers = append(speakers, routeSpeaker{ID: profile.ID, Kind: routeproposal.ProfileSpeaker, Name: clipRouteText(profile.Name, 0, 120),
				Role: clipRouteText(profile.Role, 0, 120), Identity: routeIdentity([2]any{profile, status.Selection()})})
		}
		if page.NextCursor == "" {
			return speakers, canCreate, nil
		}
		q.Before = page.NextCursor
	}
}

func (s *Service) eligibleChatMember(node *executionNode, p domain.Policy, m domain.Member) bool {
	return discussionMember(p, m) && canScheduleMemberOn(node.Transport, s.assignedStatus(node, m.ProviderID, m.AssignedAccount), m.Model)
}

func (s *Service) chatRecipients(r domain.Reader, setup chatRouteSetup, ids []domain.ID) (members []domain.ID, unavailable bool, err error) {
	members = make([]domain.ID, 0, len(ids))
	for _, id := range ids {
		member, err := r.Member(setup.channelScope(), id)
		if errors.Is(err, domain.NotFound) {
			unavailable = true
			continue
		}
		if err != nil {
			return nil, false, err
		}
		if !s.eligibleChatMember(setup.node, setup.policy, member) {
			unavailable = true
			continue
		}
		members = append(members, id)
	}
	return members, unavailable, nil
}

func routeMemberCard(m domain.Member) (string, string) {
	peer := publicMember(m)
	return clipRouteText(peer.Name, 0, 120), clipRouteText(peer.Role, 0, 120)
}

func (snap routeSnapshot) checkBotCards(r domain.Reader, scope domain.Scope) error {
	for _, speaker := range snap.Speakers {
		if speaker.Kind != routeproposal.MemberSpeaker {
			continue
		}
		m, err := r.Member(scope, speaker.ID)
		if err != nil {
			return err
		}
		if m.BotID == "" {
			continue
		}
		name, role := routeMemberCard(m)
		if m.Status != domain.MemberActive || role != speaker.Role || name != speaker.Name {
			return domain.PreconditionFailed
		}
	}
	return nil
}

func (snap routeSnapshot) modelRequest(content string) (routeproposal.Request, error) {
	in := routeproposal.Input{Message: content, Project: snap.Project}
	for _, t := range snap.Tasks {
		in.Tasks = append(in.Tasks, routeproposal.TaskCandidate{ID: t.ID, Title: t.Title, Goal: t.Goal})
	}
	for _, speaker := range snap.Speakers {
		in.Speakers = append(in.Speakers, routeproposal.SpeakerCandidate{ID: speaker.ID, Kind: speaker.Kind, Name: speaker.Name, Role: speaker.Role})
	}
	for _, source := range snap.TextSources {
		in.TextSources = append(in.TextSources, routeproposal.TextSourceCandidate{ID: source.ID, Text: source.Text})
	}
	for _, source := range snap.RecentContext {
		in.RecentContext = append(in.RecentContext, routeproposal.ContextCandidate{Kind: source.Kind, Text: source.Text})
	}
	if snap.Quote.ID != "" && snap.Quote.Content != "" {
		in.Quote = &routeproposal.Quote{Message: snap.Quote.Content}
		if slices.ContainsFunc(snap.Tasks, func(task routeTask) bool { return task.ID == snap.Quote.TaskID }) {
			in.Quote.TaskID = snap.Quote.TaskID
		}
	}
	return routeproposal.Build(in)
}

func (snap routeSnapshot) containsProposal(p routeproposal.Proposal, content string) bool {
	if p.Intent != routeproposal.Discuss && p.Intent != routeproposal.NewWork && p.Intent != routeproposal.ContinueTask && p.Intent != routeproposal.Clarify {
		return false
	}
	if p.TaskID != "" && !slices.ContainsFunc(snap.Tasks, func(t routeTask) bool { return t.ID == p.TaskID }) {
		return false
	}
	if p.Intent == routeproposal.ContinueTask && p.TaskID == "" {
		return false
	}
	if len(p.Speakers) > 1 || len(p.Speakers) == 1 && !slices.ContainsFunc(snap.Speakers, func(speaker routeSpeaker) bool {
		return speaker.ID == p.Speakers[0].ID && speaker.Kind == p.Speakers[0].Kind
	}) {
		return false
	}
	return snap.matchesTaskText(p, content)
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
