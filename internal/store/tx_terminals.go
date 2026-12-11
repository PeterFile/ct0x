package store

import (
	"agentworkspace/internal/domain"
)

const terminalSelect = `SELECT id,project_id,channel_id,provider_id,state,exit_code,signal,reason,lease_json,created_at,updated_at FROM terminal_runs`

func scanTerminal(row scanner) (run domain.TerminalRun, err error) {
	err = row.Scan(&run.ID, &run.ProjectID, &run.ChannelID, &run.ProviderID, &run.State, &run.Code,
		&run.Signal, &run.Reason, jsonInto(&run.Lease), when(&run.CreatedAt), when(&run.UpdatedAt))
	return
}

func (r repository) Terminal(scope domain.Scope, id domain.ID) (domain.TerminalRun, error) {
	return readOne(r, scanTerminal, terminalSelect+` WHERE project_id=? AND channel_id=? AND id=?`, scope.ProjectID, scope.ChannelID, id)
}

func (r repository) Terminals(scope domain.Scope) ([]domain.TerminalRun, error) {
	const scoped = terminalSelect + ` WHERE project_id=? AND channel_id=?`
	const latest = ` ORDER BY created_at DESC,id DESC`
	active, err := readList(r, scanTerminal, scoped+` AND state IN `+activeRunStates+latest, scope.ProjectID, scope.ChannelID)
	if err != nil {
		return nil, err
	}
	recent, err := readList(r, scanTerminal, scoped+` AND state NOT IN `+activeRunStates+latest+` LIMIT 32`, scope.ProjectID, scope.ChannelID)
	if err != nil {
		return nil, err
	}
	return append(active, recent...), nil
}

func (r repository) ActiveTerminals() ([]domain.TerminalRun, error) {
	return readList(r, scanTerminal, terminalSelect+` WHERE state IN `+activeRunStates)
}

func (r repository) CountActiveTerminals() (int, error) {
	return readOne(r, func(row scanner) (count int, err error) {
		err = row.Scan(&count)
		return
	}, `SELECT COUNT(*) FROM terminal_runs WHERE state IN `+activeRunStates)
}

func (r repository) InsertTerminal(run domain.TerminalRun) error {
	return r.exec(`INSERT INTO terminal_runs(id,project_id,channel_id,provider_id,state,lease_json,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?)`, run.ID, run.ProjectID, run.ChannelID, run.ProviderID, run.State, asJSON(run.Lease),
		stamp(run.CreatedAt), stamp(run.UpdatedAt))
}

func (r repository) UpdateTerminal(run domain.TerminalRun, prior domain.TerminalState, lease domain.TerminalLease) error {
	return r.change(`UPDATE terminal_runs SET state=?,exit_code=?,signal=?,reason=?,lease_json=?,updated_at=?
		WHERE id=? AND project_id=? AND channel_id=? AND provider_id=? AND state=? AND lease_json=?
		AND state IN `+activeRunStates, domain.PreconditionFailed, run.State, run.Code, run.Signal, run.Reason,
		asJSON(run.Lease), stamp(run.UpdatedAt), run.ID, run.ProjectID, run.ChannelID, run.ProviderID, prior, asJSON(lease))
}
