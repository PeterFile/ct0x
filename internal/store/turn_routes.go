package store

import "agentworkspace/internal/domain"

const turnRouteSchema = `
CREATE TABLE IF NOT EXISTS turn_routes (
    turn_id TEXT PRIMARY KEY REFERENCES turns(id) ON DELETE CASCADE,
    provider_id TEXT NOT NULL CHECK (provider_id <> ''),
    account_id TEXT NOT NULL,
    account_revision INTEGER NOT NULL,
    model TEXT NOT NULL,
    thinking_level TEXT NOT NULL,
    CHECK ((account_id = '' AND account_revision = 0) OR (account_id <> '' AND account_revision > 0))
) STRICT, WITHOUT ROWID;
`

func (r repository) TurnRoute(turnID domain.ID) (domain.ExecutionRoute, error) {
	return readOne(r, func(row scanner) (route domain.ExecutionRoute, err error) {
		err = row.Scan(&route.ProviderID, &route.AccountID, &route.AccountRevision, &route.Model, &route.ThinkingLevel)
		return
	}, `SELECT provider_id,account_id,account_revision,model,thinking_level FROM turn_routes WHERE turn_id=?`, turnID)
}

func (r repository) SaveTurnRoute(turnID domain.ID, route domain.ExecutionRoute) error {
	return r.exec(`INSERT INTO turn_routes(turn_id,provider_id,account_id,account_revision,model,thinking_level)
		VALUES(?,?,?,?,?,?)`, turnID, route.ProviderID, route.AccountID, route.AccountRevision, route.Model, route.ThinkingLevel)
}
