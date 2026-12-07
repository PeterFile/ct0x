package store

import (
	"database/sql"
	"encoding/json"
	"reflect"

	"agentworkspace/internal/domain"
)

const workspaceEffectsSourceRevision = "r8"

const workspaceEffectsDDL = `CREATE TABLE workspace_operation_effects (
	operation_id TEXT NOT NULL REFERENCES workspace_operations(id) ON DELETE RESTRICT,
	ordinal INTEGER NOT NULL CHECK(ordinal >= 0),
	relative_path TEXT NOT NULL CHECK(relative_path <> ''),
	before_state TEXT NOT NULL CHECK(json_valid(before_state) AND coalesce(json_extract(before_state, '$.kind'),'') IN ('absent','file','directory')),
	after_state TEXT NOT NULL CHECK(json_valid(after_state) AND coalesce(json_extract(after_state, '$.kind'),'') IN ('absent','file','directory')),
	observed_state TEXT CHECK(observed_state IS NULL OR (json_valid(observed_state) AND coalesce(json_extract(observed_state, '$.kind'),'') IN ('absent','file','directory'))),
	PRIMARY KEY(operation_id, ordinal),
	UNIQUE(operation_id, relative_path)
) STRICT, WITHOUT ROWID;`

func hasWorkspaceEffectsLayout(db schemaQueries) bool {
	var ready bool
	err := db.QueryRow(`SELECT
		EXISTS(SELECT 1 FROM pragma_table_list WHERE schema='main' AND name='workspace_operation_effects' AND strict=1 AND wr=1)
		AND (SELECT group_concat(name,',') FROM (SELECT name FROM pragma_table_xinfo('workspace_operation_effects') ORDER BY cid))
			='operation_id,ordinal,relative_path,before_state,after_state,observed_state'
		AND EXISTS(SELECT 1 FROM pragma_foreign_key_list('workspace_operation_effects')
			WHERE "table"='workspace_operations' AND "from"='operation_id' AND "to"='id')`).Scan(&ready)
	return err == nil && ready
}

func upgradeWorkspaceEffects(tx *sql.Tx) error {
	if _, err := tx.Exec(workspaceEffectsDDL); err != nil {
		return err
	}
	_, err := tx.Exec(`INSERT INTO workspace_operation_effects(operation_id,ordinal,relative_path,before_state,after_state,observed_state)
		SELECT id,0,relative_path,
			CASE WHEN preimage_exists=0 THEN json_object('kind','absent')
				ELSE json_object('kind','file','sha256',preimage_hash,'size',preimage_size) END,
			json_object('kind','file','sha256',after_hash,'size',after_size),
			CASE WHEN observed_hash<>'' THEN json_object('kind','file','sha256',observed_hash,'size',observed_size) ELSE NULL END
		FROM workspace_operations`)
	return err
}

type storedWorkspaceEffect struct {
	op domain.ID
	domain.WorkspaceOperationEffect
}

const selectWorkspaceEffects = `SELECT e.operation_id,e.relative_path,e.before_state,e.after_state,e.observed_state
	FROM workspace_operation_effects e JOIN workspace_operations o ON o.id=e.operation_id `

func scanWorkspaceEffect(s scanner) (out storedWorkspaceEffect, err error) {
	err = s.Scan(&out.op, &out.Path, jsonInto(&out.Before), jsonInto(&out.After), jsonInto(&out.Observed))
	return
}

func (r repository) saveWorkspaceEffects(op domain.WorkspaceOperation, desired []domain.WorkspaceOperationEffect) ([]domain.WorkspaceOperationEffect, error) {
	current, err := readList(r, scanWorkspaceEffect, selectWorkspaceEffects+" WHERE e.operation_id=? ORDER BY e.ordinal", op.ID)
	if err != nil {
		return nil, err
	}
	if len(current) != 0 && len(desired) == 0 {
		for _, row := range current {
			desired = append(desired, row.WorkspaceOperationEffect)
		}
		return desired, nil
	}
	if len(desired) == 0 {
		effect := domain.WorkspaceOperationEffect{
			Path: op.Path, Before: domain.WorkspacePathState{Kind: "absent"},
			After: domain.WorkspacePathState{Kind: "file", Size: op.AfterSize, SHA256: op.AfterHash},
		}
		if op.PreimageExists {
			effect.Before = domain.WorkspacePathState{Kind: "file", Size: op.PreimageSize, SHA256: op.PreimageHash}
		}
		desired = []domain.WorkspaceOperationEffect{effect}
	}
	if len(current) != 0 && len(current) != len(desired) {
		return nil, domain.PreconditionFailed
	}
	for i, effect := range desired {
		var observed any
		if effect.Observed != nil {
			payload, err := json.Marshal(effect.Observed)
			if err != nil {
				return nil, err
			}
			observed = string(payload)
		}
		if len(current) != 0 {
			persisted := current[i].WorkspaceOperationEffect
			if persisted.Path != effect.Path || !reflect.DeepEqual(persisted.Before, effect.Before) || !reflect.DeepEqual(persisted.After, effect.After) {
				return nil, domain.PreconditionFailed
			}
			if effect.Observed != nil {
				if err := r.change(`UPDATE workspace_operation_effects SET observed_state=? WHERE operation_id=? AND ordinal=?`,
					domain.PreconditionFailed, observed, op.ID, i); err != nil {
					return nil, err
				}
			}
			continue
		}
		before, err := json.Marshal(effect.Before)
		if err != nil {
			return nil, err
		}
		after, err := json.Marshal(effect.After)
		if err != nil {
			return nil, err
		}
		if err := r.exec(`INSERT INTO workspace_operation_effects(operation_id,ordinal,relative_path,before_state,after_state,observed_state)
			VALUES(?,?,?,?,?,?)`, op.ID, i, effect.Path, string(before), string(after), observed); err != nil {
			return nil, err
		}
	}
	return desired, nil
}
