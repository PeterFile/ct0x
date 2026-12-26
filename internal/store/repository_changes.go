package store

import (
	"strings"

	"agentworkspace/internal/domain"
)

type treeDestination struct {
	run, initial, tree, owner domain.ID
	state                     domain.WorktreeState
	application               domain.WorktreeApplication
}

func (r repository) selectedDestinations(ids []domain.ID, byRun map[domain.ID]*domain.RunChanges) error {
	rows, err := readList(r, func(row scanner) (v treeDestination, err error) {
		err = row.Scan(&v.run, &v.initial, &v.tree, &v.owner, &v.state, jsonInto(&v.application))
		return
	}, `WITH RECURSIVE lineage(run,initial,tree,owner,revision) AS (
		SELECT x.turn_id,w.tree_id,w.tree_id,w.owner_attempt_id,e.payload_json->>'revision' FROM json_each(?) ids
		CROSS JOIN run_changes x ON x.turn_id=ids.value AND x.source='worktree'
		JOIN repository_worktrees w ON w.owner_attempt_id=x.attempt_id
		JOIN audit_events e INDEXED BY idx_audit_events_entity ON e.entity_type='worktree'
			AND e.entity_id=w.tree_id AND e.project_id=x.project_id AND e.channel_id=x.channel_id AND e.event_type='worktree_seal'
		UNION
		SELECT l.run,l.initial,w.tree_id,w.owner_attempt_id,e.payload_json->>'revision' FROM lineage l
		JOIN repository_worktrees prior ON prior.tree_id=l.tree
		CROSS JOIN audit_events e INDEXED BY idx_audit_events_entity ON e.entity_type='worktree'
			AND e.entity_id=l.tree AND e.event_type='worktree_continued' AND e.project_id=prior.project_id
			AND e.channel_id=prior.channel_id AND e.payload_json->>'source_revision'=l.revision
		JOIN repository_worktrees w ON w.tree_id=e.payload_json->>'attempt_id' AND w.task_id=prior.task_id
			AND w.repository_id=prior.repository_id AND w.task_revision=prior.task_revision
		JOIN attempts a ON a.id=w.owner_attempt_id AND a.state IN ('succeeded','aborted')
		JOIN turns t ON t.id=a.turn_id AND t.task_id=a.task_id AND t.member_id=e.actor_id AND t.state=a.state
			AND t.accepted_at IS NOT NULL AND t.project_id=e.project_id AND t.channel_id=e.channel_id
		JOIN audit_events origin INDEXED BY idx_audit_events_entity ON origin.entity_type='worktree'
			AND origin.entity_id=a.id AND origin.event_type='worktree_answer_source' AND origin.seq<e.seq
			AND origin.actor_id=t.member_id AND origin.project_id=t.project_id AND origin.channel_id=t.channel_id
			AND origin.payload_json->>'continued_from'=l.owner
		JOIN task_repositories s ON s.task_id=w.task_id AND s.repository_id=w.repository_id
		JOIN turn_execution_roots source ON source.turn_id=t.id AND source.node_id=s.node_id AND source.resource_key=s.resource_key
			AND source.resolved_root=s.root_path AND source.attempt_id=a.id AND source.source_root_id=s.repository_id
			AND source.member_id=t.member_id AND source.delegation_id IS NULL
		JOIN audit_events seal INDEXED BY idx_audit_events_entity ON seal.entity_type='worktree'
			AND seal.entity_id=w.tree_id AND seal.event_type='worktree_seal' AND seal.seq<e.seq
			AND seal.actor_id=e.actor_id AND seal.project_id=e.project_id AND seal.channel_id=e.channel_id
			AND seal.payload_json->>'revision'=e.payload_json->>'revision'
		WHERE a.state='succeeded' OR (a.cancel_requested_at IS NOT NULL AND t.cancel_requested_at IS NOT NULL AND EXISTS(
			SELECT 1 FROM audit_events p WHERE p.entity_type='task_pause' AND p.entity_id=a.task_id
				AND p.event_type='pause_requested' AND p.project_id=t.project_id AND p.channel_id=t.channel_id
				AND p.payload_json->>'assignment_id'=a.assignment_id AND p.payload_json->>'interrupted_turn_id'=t.id))
	)
	SELECT l.run,l.initial,l.tree,l.owner,w.state,app.payload_json FROM lineage l
	JOIN repository_worktrees w ON w.tree_id=l.tree
	LEFT JOIN audit_events app ON app.seq=(
		SELECT seq FROM audit_events INDEXED BY idx_audit_events_entity
		WHERE entity_type='worktree' AND entity_id=l.tree AND event_type='worktree_application'
			AND project_id=w.project_id AND channel_id=w.channel_id AND actor_id='user'
		ORDER BY seq DESC LIMIT 1) AND app.payload_json->>'revision'=l.revision
	ORDER BY app.seq`, jsonArray(ids))
	if err != nil {
		return err
	}
	owners := make(map[domain.ID]domain.ID)
	for _, row := range rows {
		c := byRun[row.run]
		app := row.application
		branch := strings.TrimPrefix(app.Branch, "refs/heads/")
		for i := range c.Files {
			f := &c.Files[i]
			if f.TreeID != row.initial {
				continue
			}
			if row.tree == row.initial {
				f.WorktreeState, f.Application, f.Branch = row.state, app.State, branch
			} else if app.State == domain.WorktreeApplicationConfirmed || app.State == domain.WorktreeApplicationApplied && app.Commit != "" && branch != "" {
				f.Continuation = &domain.WorktreeDestination{AttemptID: row.tree, Application: app.State, Branch: branch}
				owners[row.tree] = row.owner
			}
		}
	}
	for _, id := range ids {
		aggregateTreeDestinations(byRun[id], owners)
	}
	return nil
}

func aggregateTreeDestinations(c *domain.RunChanges, owners map[domain.ID]domain.ID) {
	first := c.Files[0]
	c.Application, c.Branch, c.WorktreeState = first.Application, first.Branch, first.WorktreeState
	c.BaseCommit = first.BaseCommit
	if first.Continuation != nil {
		destination := *first.Continuation
		destination.AttemptID = owners[destination.AttemptID]
		c.Continuation = &destination
	}
	for _, file := range c.Files[1:] {
		if file.TreeID != first.TreeID {
			c.BaseCommit = ""
		}
		if file.WorktreeState != domain.WorktreeReleased {
			c.WorktreeState = domain.WorktreeActive
		}
		if file.Application != c.Application {
			c.Application = ""
		}
		if file.Branch != c.Branch {
			c.Branch = ""
		}
		if c.Continuation != nil {
			next := file.Continuation
			if next == nil || next.Application != c.Continuation.Application || owners[next.AttemptID] != c.Continuation.AttemptID {
				c.Continuation = nil
			} else if next.Branch != c.Continuation.Branch {
				c.Continuation.Branch = ""
			}
		}
	}
}
