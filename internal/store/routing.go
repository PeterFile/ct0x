package store

import (
	"errors"
	"time"

	"agentworkspace/internal/domain"
)

const routingSchema = `
CREATE TABLE IF NOT EXISTS member_routing(
 member_id TEXT PRIMARY KEY REFERENCES channel_members(id) ON DELETE CASCADE,
 config TEXT NOT NULL CHECK(json_valid(config)),
 reason TEXT NOT NULL DEFAULT '',
 switched_at TEXT
) STRICT, WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS route_limits(
 provider_id TEXT NOT NULL,
 account_id TEXT NOT NULL,
 auth_revision INTEGER NOT NULL,
 wakeup_id TEXT NOT NULL,
 outcome TEXT NOT NULL,
 observed_at TEXT NOT NULL,
 resets_at TEXT,
 PRIMARY KEY(provider_id,account_id,auth_revision)
) STRICT, WITHOUT ROWID;
CREATE TRIGGER IF NOT EXISTS clear_account_limit AFTER DELETE ON provider_accounts BEGIN
 DELETE FROM route_limits WHERE account_id=OLD.id;
END;
CREATE TRIGGER IF NOT EXISTS clear_auth_limit AFTER UPDATE OF auth_revision ON provider_accounts
WHEN OLD.auth_revision<>NEW.auth_revision BEGIN
 DELETE FROM route_limits WHERE account_id=OLD.id;
END;
`

func (r repository) RoutingMembers() ([]domain.RoutingMember, error) {
	return readList(r, func(row scanner) (v domain.RoutingMember, err error) {
		var cfg domain.RoutingConfig
		var id domain.ID
		err = row.Scan(&id, &v.Scope.ProjectID, &v.Scope.ChannelID, &v.Name, &v.Channel, &v.Project, &v.ProviderID, &v.Model, &v.AccountID, jsonInto(&cfg), &v.LastSwitch, maybeWhen(&v.SwitchedAt))
		v.RoutingPolicy = cfg.Policy
		v.MemberID = id
		if cfg.Source != v.ProviderID {
			v.AutoAccount, v.AutoProvider = false, false
			v.Accounts, v.Providers = nil, nil
		}
		if v.Accounts == nil {
			v.Accounts = []domain.ID{}
		}
		if v.Providers == nil {
			v.Providers = []domain.BackupProvider{}
		}
		return
	}, `SELECT m.id,m.project_id,m.channel_id,m.name,c.name,p.name,m.provider_id,m.model,COALESCE(a.account_id,d.id,''),COALESCE(r.config,'{}'),COALESCE(r.reason,''),r.switched_at
 FROM channel_members m
 JOIN channel_labels c ON c.id=m.channel_id AND c.project_id=m.project_id
 JOIN projects p ON p.id=m.project_id
 LEFT JOIN member_routing r ON r.member_id=m.id
 LEFT JOIN account_policies a ON a.owner_id=m.id AND a.owner_kind='member'
 LEFT JOIN provider_accounts d ON d.provider_id=m.provider_id AND d.is_default=1
 WHERE m.status='active' AND c.archived_at IS NULL AND p.archived_at IS NULL AND p.node_id=(SELECT id FROM execution_nodes WHERE is_default=1)
 ORDER BY p.name,c.name,m.name,m.id`)
}

func (r repository) RoutingConfig(id domain.ID) (domain.RoutingConfig, error) {
	c, err := readOne(r, func(row scanner) (v domain.RoutingConfig, err error) {
		err = row.Scan(jsonInto(&v))
		return
	}, `SELECT config FROM member_routing WHERE member_id=?`, id)
	if errors.Is(err, domain.NotFound) {
		return domain.RoutingConfig{}, nil
	}
	return c, err
}

func (r repository) SaveRouting(v domain.RoutingConfig) error {
	return r.exec(`INSERT INTO member_routing(member_id,config) VALUES(?,?) ON CONFLICT(member_id) DO UPDATE SET config=excluded.config,reason='',switched_at=NULL`, v.Policy.MemberID, asJSON(v))
}

func (r repository) RecordRouteSwitch(id domain.ID, reason string, at time.Time) error {
	return r.exec(`INSERT INTO member_routing(member_id,config,reason,switched_at) VALUES(?,'{}',?,?) ON CONFLICT(member_id) DO UPDATE SET reason=excluded.reason,switched_at=excluded.switched_at`, id, reason, stamp(at))
}

func (r repository) RouteLimits(route domain.ExecutionRoute, wakeup domain.ID) ([]domain.RouteLimit, error) {
	return readList(r, func(row scanner) (l domain.RouteLimit, err error) {
		err = row.Scan(&l.Outcome, when(&l.ObservedAt), maybeWhen(&l.ResetsAt), &l.SameWakeup)
		return
	}, `SELECT outcome,observed_at,resets_at,wakeup_id=? FROM route_limits WHERE provider_id=? AND ((account_id=? AND auth_revision=?) OR account_id='*')`, wakeup, route.ProviderID, route.AccountID, route.AccountRevision)
}

func (r repository) RecordRouteLimit(route domain.ExecutionRoute, wakeup domain.ID, l domain.RouteLimit) error {
	switch l.Outcome {
	case domain.ModelProjectSpendLimited, domain.ModelOrganizationSpendLimited, domain.ModelGatewaySpendLimited:
		route.AccountID, route.AccountRevision = "*", 0
	}
	return r.exec(`INSERT INTO route_limits(provider_id,account_id,auth_revision,wakeup_id,outcome,observed_at,resets_at) VALUES (?,?,?,?,?,?,?) ON CONFLICT(provider_id,account_id,auth_revision) DO UPDATE SET wakeup_id=excluded.wakeup_id,outcome=excluded.outcome,observed_at=excluded.observed_at,resets_at=excluded.resets_at`, route.ProviderID, route.AccountID, route.AccountRevision, wakeup, l.Outcome, stamp(l.ObservedAt), optionalTime(l.ResetsAt))
}
