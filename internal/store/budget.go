package store

import (
	"errors"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/scheduler"
)

const budgetSchema = `
CREATE TABLE IF NOT EXISTS budget_config (
	id INTEGER PRIMARY KEY CHECK(id=1),
	config TEXT NOT NULL CHECK(json_valid(config))
) STRICT;
CREATE TABLE IF NOT EXISTS budget_charges (
	turn_id TEXT PRIMARY KEY,
	project_id TEXT NOT NULL,
	member_id TEXT NOT NULL,
	task_id TEXT NOT NULL,
	created_at TEXT NOT NULL,
	rate TEXT NOT NULL CHECK(json_valid(rate)),
	state TEXT NOT NULL CHECK(state IN ('reserved','pending','settled')),
	reserved INTEGER NOT NULL CHECK(reserved>=0),
	actual INTEGER NOT NULL DEFAULT 0 CHECK(actual>=0),
	estimated INTEGER NOT NULL DEFAULT 0 CHECK(estimated>=0)
) STRICT, WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS budget_time ON budget_charges(created_at);
CREATE INDEX IF NOT EXISTS budget_project ON budget_charges(project_id,created_at);
CREATE INDEX IF NOT EXISTS budget_member ON budget_charges(member_id,created_at);
CREATE INDEX IF NOT EXISTS budget_task ON budget_charges(task_id) WHERE task_id<>'';
CREATE INDEX IF NOT EXISTS budget_pending ON budget_charges(created_at) WHERE state='pending';
`

func (r repository) BudgetConfig() (domain.BudgetConfig, error) {
	var c domain.BudgetConfig
	err := r.tx.QueryRowContext(r.ctx, `SELECT config FROM budget_config WHERE id=1`).Scan(jsonInto(&c))
	if errors.Is(dbError(err), domain.NotFound) {
		return domain.BudgetConfig{Limits: []domain.BudgetLimit{}, Rates: []domain.BudgetRate{}}, nil
	}
	return c, dbError(err)
}

func (r repository) SaveBudgetConfig(c domain.BudgetConfig) error {
	return r.exec(`INSERT INTO budget_config(id,config) VALUES(1,?) ON CONFLICT(id) DO UPDATE SET config=excluded.config`, asJSON(c))
}

func (r repository) BudgetTargetName(scope domain.BudgetScope, id domain.ID) (string, error) {
	var query string
	switch scope {
	case domain.WorkspaceBudget:
		if id != "" {
			return "", domain.Invalid
		}
		return "工作区", nil
	case domain.ProjectBudget:
		query = `SELECT name FROM projects WHERE id=?`
	case domain.TaskBudget:
		query = `SELECT title FROM tasks WHERE id=?`
	case domain.MemberBudget:
		query = `SELECT name FROM channel_members WHERE id=?`
	default:
		return "", domain.Invalid
	}
	var name string
	err := r.tx.QueryRowContext(r.ctx, query, id).Scan(&name)
	return name, dbError(err)
}

func (r repository) BudgetTargets(scope domain.BudgetScope, q string) ([]domain.BudgetTarget, error) {
	const join = ` JOIN channel_labels c ON c.id=x.channel_id JOIN projects p ON p.id=x.project_id
		WHERE c.archived_at IS NULL AND p.archived_at IS NULL AND `
	var query string
	switch scope {
	case domain.ProjectBudget:
		query = `SELECT id,name,'','' FROM projects WHERE archived_at IS NULL AND instr(lower(name),lower(?))>0`
	case domain.MemberBudget:
		query = `SELECT x.id,x.name,p.name,c.name FROM channel_members x` + join + `x.status='active' AND instr(lower(x.name),lower(?))>0`
	case domain.TaskBudget:
		query = `SELECT x.id,x.title,p.name,c.name FROM tasks x` + join + `x.status IN ('open','handover_pending') AND instr(lower(x.title),lower(?))>0`
	default:
		return nil, domain.Invalid
	}
	return readList(r, func(s scanner) (v domain.BudgetTarget, err error) {
		err = s.Scan(&v.ID, &v.Name, &v.ProjectName, &v.ChannelName)
		return
	}, query+` ORDER BY 2,1 LIMIT 50`, q)
}

func (r repository) BudgetSpending(limit domain.BudgetLimit, at time.Time) (domain.BudgetSpending, error) {
	query := `SELECT COALESCE(sum(actual),0),COALESCE(sum(estimated),0),COALESCE(sum(reserved),0) FROM budget_charges WHERE `
	local := at.Local()
	start := time.Date(local.Year(), local.Month(), 1, 0, 0, 0, 0, time.Local)
	end := start.AddDate(0, 1, 0)
	var args []any
	switch limit.Scope {
	case domain.WorkspaceBudget:
	case domain.MemberBudget:
		start = time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.Local)
		end = start.AddDate(0, 0, 1)
		query += "member_id=? AND "
		args = append(args, limit.TargetID)
	case domain.ProjectBudget:
		query += "project_id=? AND "
		args = append(args, limit.TargetID)
	case domain.TaskBudget:
		query += "task_id=? AND task_id<>''"
		args = append(args, limit.TargetID)
	default:
		return domain.BudgetSpending{}, domain.Invalid
	}
	if limit.Scope != domain.TaskBudget {
		query += "created_at>=? AND created_at<?"
		args = append(args, stamp(start), stamp(end))
	}
	return readOne(r, func(s scanner) (v domain.BudgetSpending, err error) {
		err = s.Scan(&v.ActualMicros, &v.EstimatedMicros, &v.ReservedMicros)
		return
	}, query, args...)
}

func (r repository) ReserveBudget(t domain.Turn, rate domain.BudgetRate, micros int64) error {
	return r.exec(`INSERT INTO budget_charges(turn_id,project_id,member_id,task_id,created_at,rate,state,reserved)
		VALUES(?,?,?,?,?,?,'reserved',?)`, t.ID, t.ProjectID, t.MemberID, t.TaskID, stamp(t.CreatedAt), asJSON(rate), micros)
}

func (r repository) PendingCharges() ([]domain.PendingCharge, error) {
	return readList(r, func(s scanner) (v domain.PendingCharge, err error) {
		err = s.Scan(&v.TurnID, &v.ProviderID, &v.Model, &v.ReservedUSD, when(&v.CreatedAt))
		return
	}, `SELECT turn_id,rate->>'$.provider_id',rate->>'$.model',reserved/1000000.0,created_at FROM budget_charges
		WHERE state='pending' ORDER BY created_at,turn_id LIMIT 100`)
}

func (r repository) SettleBudget(id domain.ID, actual int64) error {
	return r.change(`UPDATE budget_charges SET state='settled',reserved=0,actual=? WHERE turn_id=? AND state='pending'`, domain.Conflict, actual, id)
}

func (r repository) finishBudget(t domain.Turn) error {
	if scheduler.Active(t.State) {
		return nil
	}
	var rate domain.BudgetRate
	err := r.tx.QueryRowContext(r.ctx, `SELECT rate FROM budget_charges WHERE turn_id=? AND state='reserved'`, t.ID).Scan(jsonInto(&rate))
	if errors.Is(dbError(err), domain.NotFound) {
		return nil
	}
	if err != nil {
		return dbError(err)
	}
	amount, ok := budgetCharge(t, rate)
	if !ok {
		return r.exec(`UPDATE budget_charges SET state='pending' WHERE turn_id=?`, t.ID)
	}
	return r.exec(`UPDATE budget_charges SET state='settled',reserved=0,actual=?,estimated=? WHERE turn_id=?`, amount.ActualMicros, amount.EstimatedMicros, t.ID)
}
