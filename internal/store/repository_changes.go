package store

import (
	"strings"

	"agentworkspace/internal/domain"
)

const verifiedSyncEvents = `JOIN audit_events seal INDEXED BY idx_audit_events_entity ON seal.entity_type='worktree'
			AND seal.entity_id=s.tree_id AND seal.project_id=s.project_id AND seal.channel_id=s.channel_id
			AND seal.event_type='worktree_seal' AND seal.actor_id='user' AND seal.payload_json->>'revision'=s.revision
			AND seal.payload_json->>'base_commit'=s.target_commit AND seal.payload_json->>'tree'=s.result_tree
		JOIN audit_events sync INDEXED BY idx_audit_events_entity ON sync.entity_type='worktree' AND sync.entity_id=s.previous_tree_id
			AND sync.project_id=s.project_id AND sync.channel_id=s.channel_id AND sync.actor_id='user' AND sync.event_type='worktree_synchronized'
			AND sync.payload_json->>'tree_id'=s.tree_id AND sync.payload_json->>'repository_id'=s.repository_id
			AND sync.payload_json->>'revision'=s.revision AND sync.payload_json->>'attempt_id'=s.attempt_id`

type treeDestination struct {
	run, initial, tree, owner domain.ID
	state                     domain.WorktreeState
	changed                   bool
	next                      *treeDestination
	application               domain.WorktreeApplication
}

func (r repository) selectedDestinations(ids []domain.ID, byRun map[domain.ID]*domain.RunChanges) error {
	rows, err := readList(r, func(row scanner) (v treeDestination, err error) {
		err = row.Scan(&v.run, &v.initial, &v.tree, &v.owner, &v.state, &v.changed, jsonInto(&v.application))
		return
	}, `WITH RECURSIVE lineage(run,initial,tree,owner,revision,changed,origin) AS (
		SELECT x.turn_id,w.tree_id,w.tree_id,w.owner_attempt_id,e.payload_json->>'revision',COALESCE(e.payload_json->>'changed',1),w.tree_id FROM json_each(?) ids
		CROSS JOIN run_changes x ON x.turn_id=ids.value AND x.source='worktree'
		JOIN repository_worktrees w ON w.owner_attempt_id=x.attempt_id
		LEFT JOIN audit_events e INDEXED BY idx_audit_events_entity ON e.entity_type='worktree'
			AND e.entity_id=w.tree_id AND e.project_id=x.project_id AND e.channel_id=x.channel_id AND e.event_type='worktree_seal'
		UNION
		SELECT l.run,l.initial,s.tree_id,l.owner,s.revision,l.changed,l.origin FROM lineage l
		JOIN repository_worktrees prior ON prior.tree_id=l.origin AND prior.owner_attempt_id=l.owner
		CROSS JOIN worktree_syncs s ON s.previous_tree_id=l.tree AND s.previous_revision=l.revision
			AND s.attempt_id=l.owner AND s.original_tree_id=l.origin AND s.repository_id=prior.repository_id AND s.status<>'pending'
		`+verifiedSyncEvents+`
		UNION
		SELECT l.run,l.initial,w.tree_id,w.owner_attempt_id,e.payload_json->>'revision',l.changed,w.tree_id FROM lineage l
		JOIN repository_worktrees prior ON prior.tree_id=l.origin AND prior.owner_attempt_id=l.owner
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
		WHERE a.state='succeeded' OR (a.cancel_requested_at IS NOT NULL AND t.cancel_requested_at IS NOT NULL AND (EXISTS(
			SELECT 1 FROM audit_events p WHERE p.entity_type='task_pause' AND p.entity_id=a.task_id
				AND p.event_type='pause_requested' AND p.project_id=t.project_id AND p.channel_id=t.channel_id
				AND p.payload_json->>'assignment_id'=a.assignment_id AND p.payload_json->>'interrupted_turn_id'=t.id)
			OR EXISTS(SELECT 1 FROM task_executor_switches x WHERE x.attempt_id=a.id AND x.turn_id=t.id
				AND x.task_id=a.task_id AND x.task_revision=a.task_revision AND x.assignment_id=a.assignment_id
				AND x.project_id=t.project_id AND x.channel_id=t.channel_id AND x.member_id=t.member_id
				AND x.status IN ('ready','applied'))))
	)
	SELECT l.run,l.initial,l.tree,l.owner,w.state,l.changed,app.payload_json FROM lineage l
	JOIN repository_worktrees w ON w.tree_id=l.origin
	LEFT JOIN audit_events app ON app.seq=(
		SELECT seq FROM audit_events INDEXED BY idx_audit_events_entity
		WHERE entity_type='worktree' AND entity_id=l.tree AND event_type='worktree_application'
			AND project_id=w.project_id AND channel_id=w.channel_id AND actor_id='user'
		ORDER BY seq DESC LIMIT 1) AND app.payload_json->>'revision'=l.revision
	ORDER BY app.seq`, jsonArray(ids))
	if err != nil {
		return err
	}
	byTree := make(map[domain.ID]*treeDestination)
	inventory := make(map[domain.ID][]*treeDestination)
	for i := range rows {
		row := &rows[i]
		if row.tree == row.initial {
			byTree[row.tree] = row
			inventory[row.run] = append(inventory[row.run], row)
		}
	}
	for i := range rows {
		row := &rows[i]
		app := row.application
		if row.tree != row.initial && (app.State == domain.WorktreeApplicationConfirmed || app.State == domain.WorktreeApplicationApplied && app.Commit != "" && row.branch() != "") {
			byTree[row.initial].next = row
		}
	}
	for _, id := range ids {
		c := byRun[id]
		for i := range c.Files {
			f := &c.Files[i]
			tree := byTree[f.TreeID]
			if tree == nil || tree.run != id {
				return domain.PreconditionFailed
			}
			f.WorktreeState, f.Application, f.Branch = tree.state, tree.application.State, tree.branch()
			if tree.next != nil {
				f.Continuation = tree.next.destination(tree.next.tree)
			}
		}
		aggregateTreeDestinations(c, inventory[id])
	}
	return nil
}

func (d treeDestination) branch() string {
	return strings.TrimPrefix(d.application.Branch, "refs/heads/")
}

func (d treeDestination) destination(id domain.ID) *domain.WorktreeDestination {
	return &domain.WorktreeDestination{AttemptID: id, Application: d.application.State, Branch: d.branch()}
}

func aggregateTreeDestinations(c *domain.RunChanges, trees []*treeDestination) {
	if len(trees) > 1 {
		c.BaseCommit = ""
	}
	c.WorktreeState = domain.WorktreeReleased
	var seenChanges bool
	for _, tree := range trees {
		if tree.state != domain.WorktreeReleased {
			c.WorktreeState = domain.WorktreeActive
		}
		if !tree.changed {
			continue
		}
		if !seenChanges {
			seenChanges = true
			c.Application, c.Branch = tree.application.State, tree.branch()
			if tree.next != nil {
				c.Continuation = tree.next.destination(tree.next.owner)
			}
			continue
		}
		if tree.application.State != c.Application {
			c.Application = ""
		}
		if tree.branch() != c.Branch {
			c.Branch = ""
		}
		if c.Continuation != nil {
			next := tree.next
			if next == nil || next.application.State != c.Continuation.Application || next.owner != c.Continuation.AttemptID {
				c.Continuation = nil
			} else if next.branch() != c.Continuation.Branch {
				c.Continuation.Branch = ""
			}
		}
	}
}
