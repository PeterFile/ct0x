package platform_test

import (
	"errors"
	"testing"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/store"
)

func TestNetworkPolicyPrecedenceAndPersistence(t *testing.T) {
	f := newFixture(t)
	offline, public, inherit := domain.NetworkOffline, domain.NetworkPublicEgress, domain.NetworkMode("")
	read := func(scope domain.Scope, want domain.NetworkMode) {
		t.Helper()
		policy, err := f.s.Policy(f.ctx, scope)
		if err != nil || policy.EffectiveNetworkMode != want {
			t.Fatalf("network mode = %q, want %q, err = %v", policy.EffectiveNetworkMode, want, err)
		}
	}
	save := func(tier domain.PolicyTier, mode *domain.NetworkMode, mutation string, want domain.NetworkMode) {
		t.Helper()
		policy, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{Tier: tier, NetworkMode: mode}, key(mutation))
		if err != nil || policy.EffectiveNetworkMode != want {
			t.Fatalf("network mode = %q, want %q, err = %v", policy.EffectiveNetworkMode, want, err)
		}
		read(f.scope, want)
	}

	read(f.scope, offline)
	save(domain.ReadOnlyCollab, nil, "read-only default", offline)
	save(domain.AuthorizedWrite, nil, "write default", public)
	save(domain.AuthorizedWrite, &offline, "channel offline", offline)
	save(domain.AuthorizedWrite, nil, "older settings form omits mode", offline)
	save(domain.AuthorizedWrite, &inherit, "restore tier default", public)
	save(domain.AuthorizedWrite, &offline, "offline override for topic", offline)

	topic := f.scope
	topic.ThreadID = f.message(t, domain.MessageInput{Content: "确认话题的网络策略", Routing: domain.RoutePublic}, key("network topic")).Message.ThreadID
	if topic.ThreadID == "" {
		t.Fatal("message is missing its topic")
	}
	if _, err := f.s.SavePolicy(f.ctx, topic, domain.PolicyInput{Tier: domain.ReadOnlyCollab}, key("topic tier")); err != nil {
		t.Fatal(err)
	}
	read(topic, offline)
	save(domain.AuthorizedWrite, &public, "change channel after topic policy", public)
	read(topic, public)
	save(domain.AuthorizedWrite, &offline, "restore offline channel", offline)

	sibling, err := f.s.CreateChannel(f.ctx, f.scope.ProjectID, domain.ChannelInput{Name: "同项目另一个频道"}, key("sibling"))
	if err != nil {
		t.Fatal(err)
	}
	read(domain.Scope{ProjectID: f.scope.ProjectID, ChannelID: sibling.ID}, offline)
	project, err := f.s.CreateProject(f.ctx, domain.ProjectInput{Name: "授权写入项目", PolicyTier: domain.AuthorizedWrite,
		CreateDefaultChannel: true}, key("project with write tier default"))
	if err != nil {
		t.Fatal(err)
	}
	read(domain.Scope{ProjectID: project.ID, ChannelID: project.DefaultChannelID}, public)

	invalid := domain.NetworkMode("host_network")
	if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{NetworkMode: &invalid}, key("invalid channel mode")); !errors.Is(err, domain.Invalid) {
		t.Fatalf("invalid channel mode = %v", err)
	}
	if err := f.s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.db.Close(); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(f.databasePath)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.View(f.ctx, func(r domain.Reader) error {
		policy, err := r.Policy(f.scope)
		if err != nil {
			return err
		}
		if policy.NetworkMode == nil || *policy.NetworkMode != offline {
			t.Fatalf("reopened database lost network settings: %+v", policy.PolicyInput)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestNetworkPolicyBindsProviderRequest(t *testing.T) {
	f := newFixture(t)
	member := f.member(t, "联网策略验证", domain.Permanent)
	if err := f.s.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	send := func(mutation string, want domain.NetworkMode) {
		t.Helper()
		f.message(t, domain.MessageInput{Content: "检查会话网络策略", Routing: domain.RouteDirect,
			RecipientMemberIDs: []domain.ID{member.ID}}, key(mutation))
		req := nextRun(t, f.p)
		if req.NetworkMode != want || req.MCPToken == "" || req.MCPURL == "" {
			t.Fatalf("provider received mode %q, want %q, session MCP attached = %t", req.NetworkMode, want, req.MCPToken != "" && req.MCPURL != "")
		}
	}
	send("offline turn", domain.NetworkOffline)
	if _, err := f.s.SavePolicy(f.ctx, f.scope, domain.PolicyInput{Tier: domain.AuthorizedWrite}, key("authorized-write policy")); err != nil {
		t.Fatal(err)
	}
	send("public turn", domain.NetworkPublicEgress)
}
