package platform

import (
	"encoding/json"

	"agentworkspace/internal/contextpack"
	"agentworkspace/internal/domain"
)

var staleBotRoster = domain.Problem{Code: domain.PreconditionFailed, Message: "Bot 的公开资料已变化，本轮未启动"}

type botRoster struct {
	listed    map[domain.ID]bool
	Workspace map[domain.ID]string `json:"workspace_bots"`
	Channel   string               `json:"channel_peers,omitempty"`
}

func publicRosterEntry(entry domain.BotRosterEntry) domain.BotRosterEntry {
	entry.Name = textExcerpt(publicBotText(entry.Name), 100)
	entry.Role = textExcerpt(publicBotText(entry.Role), 320)
	return entry
}

func channelBotPeers(r domain.Reader, scope domain.Scope, self domain.ID) ([]domain.ChannelBotPeer, error) {
	peers, err := r.ChannelBotPeers(scope, self)
	if err != nil {
		return nil, err
	}
	for i := range peers {
		peers[i].Name = publicBotText(peers[i].Name)
		peers[i].Role = publicBotText(peers[i].Role)
	}
	return peers, nil
}

func teammateCard(id domain.ID, name, role string) contextpack.Teammate {
	return contextpack.Teammate{ID: id, Name: textExcerpt(name, 100), Role: textExcerpt(role, 200)}
}

func peerRevision(peers []domain.ChannelBotPeer, listed map[domain.ID]bool) string {
	if len(peers) == 0 {
		return ""
	}
	if listed == nil {
		return routeIdentity(peers)
	}
	var visible []contextpack.Teammate
	for _, peer := range peers {
		if listed[peer.MemberID] {
			visible = append(visible, teammateCard(peer.MemberID, peer.Name, peer.Role))
		}
	}
	if len(visible) == 0 {
		return ""
	}
	return routeIdentity(visible)
}

func (b botRoster) check(r domain.Reader, scope domain.Scope, self domain.ID) error {
	if scope.ChannelID != "" {
		peers, err := channelBotPeers(r, scope, self)
		if err != nil {
			return err
		}
		if b.Channel != peerRevision(peers, b.listed) {
			return staleBotRoster
		}
	}
	if len(b.Workspace) == 0 {
		return nil
	}
	ids := make([]domain.ID, 0, len(b.Workspace))
	for id := range b.Workspace {
		ids = append(ids, id)
	}
	entries, err := r.BotRosterByID(self, ids)
	if err != nil {
		return err
	}
	if len(entries) != len(ids) {
		return staleBotRoster
	}
	for _, entry := range entries {
		if b.Workspace[entry.ID] != routeIdentity(publicRosterEntry(entry)) {
			return staleBotRoster
		}
	}
	return nil
}

func currentBotRoster(r domain.Reader, scope domain.Scope, self domain.ID, raw string) (botRoster, error) {
	var b botRoster
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &b); err != nil {
			return b, err
		}
	}
	if self != "" && b.Workspace == nil {
		return b, staleBotRoster
	}
	return b, b.check(r, scope, self)
}

func (s *preparedBotSession) restoreRoster(r domain.Reader, self domain.ID, raw string) error {
	if !s.resume || s.singleUse != "" || s.progress.nativeID == "" {
		return nil
	}
	previous, err := currentBotRoster(r, domain.Scope{}, self, raw)
	if err == staleBotRoster {
		s.resume = false
		return nil
	}
	s.previousRoster = previous.Workspace
	return err
}

func (s preparedBotSession) roster(next sessionContinuation, sent []domain.BotRosterEntry) botRoster {
	visible := s.previousRoster
	if next.nativeID == "" {
		visible = make(map[domain.ID]string, len(sent))
	}
	for _, entry := range sent {
		visible[entry.ID] = routeIdentity(entry)
	}
	return botRoster{Workspace: visible}
}

func (b botRoster) encode() string {
	if b.Workspace == nil && b.Channel == "" {
		return ""
	}
	data, _ := json.Marshal(b)
	return string(data)
}

func (p *preparedRun) prepareRoster(s preparedBotSession, next sessionContinuation, peers []domain.ChannelBotPeer) {
	if s.botRevision != "" {
		p.launchRoster = s.roster(next, p.delivered.workspaceBots)
	}
	p.launchRoster.Channel = peerRevision(peers, nil)
	if !p.request.SingleUse {
		p.sessionRoster = p.launchRoster.encode()
	}
	if next.nativeID == "" {
		p.launchRoster.listed = p.delivered.teammates
		p.launchRoster.Channel = peerRevision(peers, p.launchRoster.listed)
	}
}

func (p preparedRun) recordRoster(tx domain.Transaction) error {
	if p.sessionRoster == "" || p.sessionRoster == p.session.BotRosterJSON {
		return nil
	}
	return tx.RecordSessionBotRoster(p.session.ID, p.sessionRoster)
}

func (p preparedRun) checkRoster(tx domain.Transaction, scope domain.Scope, self domain.ID) error {
	if p.launchRoster.Workspace == nil && p.launchRoster.Channel == "" {
		return nil
	}
	if err := p.launchRoster.check(tx, scope, self); err != nil {
		return err
	}
	if p.request.NativeSessionID != "" {
		return p.recordRoster(tx)
	}
	return nil
}
