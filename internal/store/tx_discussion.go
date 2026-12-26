package store

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"

	"agentworkspace/internal/domain"
)

const discussionWakeEligibility = `w.attempt_id IS NULL AND (
	(w.reason IN ('discussion_invitation','discussion_reply') AND w.task_id IS NULL AND w.assignment_id IS NULL)
	OR (w.reason GLOB 'discussion_invitation:?*' AND w.task_id IS NOT NULL AND w.assignment_id IS NOT NULL
		AND EXISTS(SELECT 1 FROM turns source JOIN wakeups origin ON origin.id=source.wakeup_id
		WHERE source.id=substr(w.reason, length('discussion_invitation:')+1) AND source.task_id=w.task_id
		AND source.member_id=w.member_id AND source.channel_id=w.channel_id AND source.project_id=w.project_id
		AND origin.assignment_id=w.assignment_id AND (origin.reason GLOB 'delegation:*' OR origin.reason GLOB 'delegation_report:*'))))`

const discussionWakeJoin = `w.delivery_id=dl.id AND w.project_id=dl.project_id AND w.channel_id=dl.channel_id
	AND w.member_id=dl.recipient_member_id AND ` + discussionWakeEligibility

const discussionEventScope = `e.project_id=? AND e.channel_id=?`

type discussionEventMetadata struct {
	Version          json.RawMessage `json:"v,omitempty"`
	TriggerMessageID domain.ID       `json:"trigger_message_id,omitempty"`
	*domain.DiscussionRoute
}

func parseDiscussionMetadata(raw string) (discussionEventMetadata, error) {
	var metadata discussionEventMetadata
	if err := json.Unmarshal([]byte(raw), &metadata); err != nil {
		return metadata, domain.PreconditionFailed
	}
	if len(metadata.Version) == 0 {
		if metadata.DiscussionRoute != nil {
			return metadata, domain.PreconditionFailed
		}
		return metadata, nil
	}
	if string(metadata.Version) != "2" || !validDiscussionRoute(metadata.DiscussionRoute) {
		return metadata, domain.PreconditionFailed
	}
	return metadata, nil
}

func validDiscussionRoute(route *domain.DiscussionRoute) bool {
	if route == nil || route.Depth < 1 || route.Depth > 65 || route.PolicyRevision < 0 || (route.PolicyID == "") != (route.PolicyRevision == 0) || strings.TrimSpace(route.Outcome) == "" {
		return false
	}
	if route.TaskTurnID != "" && (route.Depth != 1 || route.ParentDeliveryID == "") {
		return false
	}
	if route.BodyFingerprint == "" {
		return true
	}
	if len(route.BodyFingerprint) != 64 || strings.ToLower(route.BodyFingerprint) != route.BodyFingerprint {
		return false
	}
	_, err := hex.DecodeString(route.BodyFingerprint)
	return err == nil
}

func (r repository) Discussion(scope domain.Scope, sourceMessageID domain.ID) (domain.Discussion, error) {
	query, args := `SELECT d.project_id,d.channel_id,d.origin_message_id,d.root_inviter_id,
		d.max_invite_hops,d.max_targeted_wakes,d.work_returned_at IS NOT NULL,d.created_at
		FROM channel_discussions d WHERE d.project_id=? AND d.channel_id=? AND d.origin_message_id=COALESCE((
			SELECT e.origin_message_id FROM channel_discussion_events e WHERE e.message_id=? AND e.project_id=d.project_id
			AND e.channel_id=d.channel_id),?)`, []any{scope.ProjectID, scope.ChannelID, sourceMessageID, sourceMessageID}
	d, err := readOne(r, func(row scanner) (d domain.Discussion, err error) {
		err = row.Scan(&d.ProjectID, &d.ChannelID, &d.OriginMessageID, &d.RootInviterID,
			&d.MaxInviteHops, &d.MaxTargetedWakes, &d.Closed, when(&d.CreatedAt))
		return
	}, query, args...)
	if err != nil {
		return d, err
	}
	type event struct {
		step, wakes, pending int
		anchored             bool
		id, deliveryID       domain.ID
		kind                 domain.DiscussionEventKind
		json                 string
	}
	events, err := readList(r, func(row scanner) (e event, err error) {
		err = row.Scan(&e.id, &e.step, &e.kind, &e.deliveryID, &e.json, &e.wakes, &e.pending, &e.anchored)
		return
	}, `SELECT e.message_id,e.step,e.kind,COALESCE(e.delivery_id,''),e.message_json,COUNT(w.id),
		COUNT(w.id) FILTER (WHERE w.state IN ('pending','claimed')),
		COALESCE(MAX(w.id IS NOT NULL AND dl.id=e.delivery_id AND dl.recipient_member_id=e.recipient_id),0)
		FROM channel_discussion_events e
		LEFT JOIN deliveries dl ON dl.message_id=e.message_id AND dl.project_id=e.project_id AND dl.channel_id=e.channel_id
		AND (e.message_json->>'v'=2 OR dl.id=e.delivery_id)
		LEFT JOIN wakeups w ON `+discussionWakeJoin+`
		WHERE e.origin_message_id=? AND `+discussionEventScope+`
		GROUP BY e.message_id ORDER BY e.step`, d.OriginMessageID, d.ProjectID, d.ChannelID)
	if err != nil {
		return d, err
	}
	legacyInvites := 0
	for _, e := range events {
		metadata, err := parseDiscussionMetadata(e.json)
		if err != nil {
			return d, err
		}
		d.Step = e.step
		if e.step == 1 {
			d.TriggerMessageID = metadata.TriggerMessageID
			if metadata.DiscussionRoute != nil {
				d.TaskTurnID = metadata.TaskTurnID
			}
		}
		if e.kind == domain.DiscussionInvite {
			d.LatestInvitationID = e.id
		}
		d.PendingWakes += e.pending
		d.Closed = d.Closed || e.kind == domain.DiscussionResolve
		if metadata.DiscussionRoute == nil {
			if e.kind == domain.DiscussionInvite {
				legacyInvites++
			}
			if e.deliveryID != "" {
				d.TargetedWakes++
			}
			continue
		}
		if !validDiscussionAnchor(e.deliveryID, e.wakes, e.anchored) {
			return d, domain.PreconditionFailed
		}
		d.Versioned = true
		if e.kind == domain.DiscussionInvite && e.wakes > 0 {
			d.TargetedWakes += e.wakes
			d.InviteHops = max(d.InviteHops, metadata.Depth)
		}
	}
	d.InviteHops = max(d.InviteHops, legacyInvites)
	d.Closed = d.Closed || d.Versioned && d.PendingWakes == 0
	return d, nil
}

func validDiscussionAnchor(deliveryID domain.ID, wakes int, anchored bool) bool {
	return wakes == 0 && deliveryID == "" || wakes > 0 && anchored
}

func (r repository) DiscussionBranch(scope domain.Scope, deliveryID, memberID domain.ID) (domain.DiscussionBranch, error) {
	var branch domain.DiscussionBranch
	if scope.ProjectID == "" || scope.ChannelID == "" || deliveryID == "" || memberID == "" {
		return branch, domain.NotFound
	}
	type event struct {
		messageID, actorID, anchorID, recipientID domain.ID
		json                                      string
		legacyDepth                               int
	}
	e, err := readOne(r, func(row scanner) (e event, err error) {
		err = row.Scan(&e.messageID, &e.actorID, &e.anchorID, &e.recipientID, &e.json, &e.legacyDepth)
		return
	}, `SELECT e.message_id,e.actor_id,COALESCE(e.delivery_id,''),COALESCE(e.recipient_id,''),e.message_json,
		(SELECT COUNT(*) FROM channel_discussion_events prior WHERE prior.origin_message_id=e.origin_message_id
			AND prior.step<=e.step AND prior.kind='invite' AND prior.message_json->>'v' IS NULL)
		FROM deliveries dl JOIN wakeups w ON `+discussionWakeJoin+`
		JOIN channel_discussion_events e ON e.message_id=dl.message_id AND e.project_id=dl.project_id
		AND e.channel_id=dl.channel_id
		JOIN messages m ON m.id=e.message_id AND m.project_id=e.project_id AND m.channel_id=e.channel_id
		WHERE dl.id=? AND dl.recipient_member_id=? AND `+discussionEventScope+``, deliveryID, memberID,
		scope.ProjectID, scope.ChannelID)
	if err != nil {
		return branch, err
	}
	metadata, err := parseDiscussionMetadata(e.json)
	if err != nil {
		return branch, err
	}
	branch.MessageID, branch.ActorID = e.messageID, e.actorID
	if metadata.DiscussionRoute == nil {
		if e.anchorID != deliveryID || e.recipientID != memberID {
			return branch, domain.NotFound
		}
		branch.Depth = e.legacyDepth
	} else {
		branch.Depth, branch.PolicyID, branch.PolicyRevision = metadata.Depth, metadata.PolicyID, metadata.PolicyRevision
	}
	branch.Discussion, err = r.Discussion(scope, e.messageID)
	if err != nil {
		return branch, err
	}
	for _, messageID := range [...]domain.ID{branch.OriginMessageID, branch.TriggerMessageID} {
		if messageID != "" && messageID != branch.MessageID {
			if _, err := r.Message(scope, messageID); err != nil {
				return branch, err
			}
		}
	}
	return branch, nil
}

func (r repository) DiscussionHasFollowup(scope domain.Scope, deliveryID domain.ID) (bool, error) {
	return discussionEventExists(r, `AND e.message_json->>'parent_delivery_id'=?`, scope, deliveryID)
}

func (r repository) DiscussionFingerprintSeen(scope domain.Scope, originID domain.ID, fingerprint string) (bool, error) {
	return discussionEventExists(r, `AND e.origin_message_id=? AND e.message_json->>'body_fingerprint'=?`, scope, originID, fingerprint)
}

func (r repository) DiscussionParticipants(scope domain.Scope, root domain.ID) ([]domain.ID, error) {
	return readList(r, func(row scanner) (id domain.ID, err error) {
		err = row.Scan(&id)
		return
	}, `SELECT recipient_member_id FROM deliveries
		WHERE project_id=?1 AND channel_id=?2 AND message_id=?3 AND task_input=0
		UNION
		SELECT b.recipient_id FROM root_budget_deliveries b JOIN wakeups w ON w.delivery_id=b.delivery_id
		WHERE b.project_id=?1 AND b.channel_id=?2 AND b.root_message_id=?3 AND `+discussionWakeEligibility,
		scope.ProjectID, scope.ChannelID, root)
}

func (r repository) PrivateDiscussionBarrier(scope domain.Scope, originID, excludeDeliveryID domain.ID) (domain.PrivateDiscussionBarrier, error) {
	var b domain.PrivateDiscussionBarrier
	err := r.tx.QueryRowContext(r.ctx, `SELECT
		(SELECT COUNT(w.id)
			FROM channel_discussion_events e
			JOIN deliveries dl ON dl.message_id=e.message_id AND dl.project_id=e.project_id AND dl.channel_id=e.channel_id
			JOIN wakeups w ON `+discussionWakeJoin+`
			WHERE e.origin_message_id=?1 AND e.step=1 AND e.project_id=?2 AND e.channel_id=?3
				AND w.reason='discussion_invitation' AND w.state IN ('pending','claimed')
				AND (?4='' OR dl.id<>?4)
				AND NOT EXISTS(
					SELECT 1 FROM channel_discussion_events f
					WHERE f.project_id=e.project_id AND f.channel_id=e.channel_id
						AND f.message_json->>'v'=2 AND f.message_json->>'parent_delivery_id'=dl.id
				)),
		EXISTS(
			SELECT 1 FROM channel_discussion_events e
			JOIN deliveries dl ON dl.id=e.delivery_id AND dl.project_id=e.project_id AND dl.channel_id=e.channel_id
			JOIN wakeups w ON `+discussionWakeJoin+`
			WHERE e.origin_message_id=?1 AND e.step>1 AND e.project_id=?2 AND e.channel_id=?3
				AND w.reason='discussion_reply'
		),
		(SELECT COUNT(*) FROM messages m
			JOIN channel_discussion_events e ON e.message_id=m.id AND e.project_id=m.project_id AND e.channel_id=m.channel_id
			WHERE m.project_id=?2 AND m.channel_id=?3 AND m.background=1 AND m.reply_to_message_id=?1
				AND e.origin_message_id=?1),
		EXISTS(
			SELECT 1 FROM channel_discussions d
			WHERE d.origin_message_id=?1 AND d.project_id=?2 AND d.channel_id=?3
				AND (d.work_returned_at IS NOT NULL OR EXISTS(
					SELECT 1 FROM channel_discussion_events e
					WHERE e.origin_message_id=d.origin_message_id AND e.project_id=d.project_id AND e.channel_id=d.channel_id
						AND e.kind='resolve'
				))
		)`, originID, scope.ProjectID, scope.ChannelID, excludeDeliveryID).Scan(
		&b.WaitingInvitees, &b.ReplyScheduled, &b.RepliesCount, &b.ExplicitlyClosed,
	)
	return b, dbError(err)
}

func discussionEventExists(r repository, predicate string, scope domain.Scope, args ...any) (bool, error) {
	return readOne(r, func(row scanner) (found bool, err error) {
		err = row.Scan(&found)
		return
	}, `SELECT EXISTS(SELECT 1 FROM channel_discussion_events e WHERE `+discussionEventScope+`
		AND e.message_json->>'v'=2 `+predicate+`)`, append([]any{scope.ProjectID, scope.ChannelID}, args...)...)
}

func (r repository) InsertDiscussion(d domain.Discussion) error {
	return r.exec(`INSERT INTO channel_discussions(origin_message_id,project_id,channel_id,root_inviter_id,
		max_invite_hops,max_targeted_wakes,created_at) VALUES(?,?,?,?,?,?,?)`,
		d.OriginMessageID, d.ProjectID, d.ChannelID, d.RootInviterID,
		d.MaxInviteHops, d.MaxTargetedWakes, stamp(d.CreatedAt))
}

func (r repository) InsertDiscussionEvent(e domain.DiscussionEvent) error {
	metadata := discussionEventMetadata{TriggerMessageID: e.TriggerMessageID, DiscussionRoute: e.Route}
	if e.Route != nil {
		if err := r.validateDiscussionEvent(e); err != nil {
			return err
		}
		metadata.Version = json.RawMessage("2")
	}
	return r.exec(`INSERT INTO channel_discussion_events(message_id,origin_message_id,project_id,channel_id,
		step,source_message_id,kind,actor_id,recipient_id,delivery_id,related_invitation_id,expected_reply,message_json,created_at)
		VALUES(?,?,?,?,(SELECT COALESCE(MAX(step),0)+1 FROM channel_discussion_events WHERE origin_message_id=?),?,?,?,?,?,?,?,?,?)`,
		e.MessageID, e.OriginMessageID, e.ProjectID, e.ChannelID, e.OriginMessageID,
		e.SourceMessageID, e.Kind, e.ActorID, nullZero(e.RecipientID), nullZero(e.DeliveryID),
		nullZero(e.RelatedInvitationID), e.ExpectedReply, asJSON(metadata), stamp(e.CreatedAt))
}

func (r repository) validateDiscussionEvent(e domain.DiscussionEvent) error {
	if !validDiscussionRoute(e.Route) || e.SourceMessageID != e.MessageID {
		return domain.Invalid
	}
	p, err := r.Policy(e.Scope)
	if err != nil && !errors.Is(err, domain.NotFound) {
		return err
	}
	if p.ID != e.Route.PolicyID || p.Revision != e.Route.PolicyRevision {
		return domain.PreconditionFailed
	}
	message, err := r.Message(e.Scope, e.MessageID)
	if err != nil {
		return err
	}
	if message.SenderID != e.ActorID {
		return domain.PreconditionFailed
	}
	if err := r.validateDiscussionParent(e); err != nil {
		return err
	}
	type wakeAnchors struct {
		wakes    int
		anchored bool
	}
	wakes, err := readOne(r, func(row scanner) (a wakeAnchors, err error) {
		err = row.Scan(&a.wakes, &a.anchored)
		return
	}, `SELECT COUNT(w.id),COALESCE(MAX(dl.id=? AND dl.recipient_member_id=?),0)
		FROM deliveries dl JOIN wakeups w ON `+discussionWakeJoin+`
		WHERE dl.message_id=? AND dl.project_id=? AND dl.channel_id=?`,
		e.DeliveryID, e.RecipientID, e.MessageID, e.ProjectID, e.ChannelID)
	if err != nil {
		return err
	}
	if !validDiscussionAnchor(e.DeliveryID, wakes.wakes, wakes.anchored) {
		return domain.PreconditionFailed
	}
	return nil
}

func (r repository) validateDiscussionParent(e domain.DiscussionEvent) error {
	parentDelivery := e.Route.ParentDeliveryID
	if parentDelivery != "" {
		used, err := r.DiscussionHasFollowup(e.Scope, parentDelivery)
		if err != nil {
			return err
		}
		if used {
			return domain.Conflict
		}
	}
	if e.RelatedInvitationID != "" {
		parent, err := r.DiscussionBranch(e.Scope, parentDelivery, e.ActorID)
		if err != nil {
			return err
		}
		if parent.OriginMessageID != e.OriginMessageID || parent.MessageID != e.RelatedInvitationID || parent.Depth+1 != e.Route.Depth {
			return domain.PreconditionFailed
		}
		return nil
	}
	if e.OriginMessageID != e.MessageID || e.Route.Depth != 1 {
		return domain.PreconditionFailed
	}
	if parentDelivery == "" {
		if e.ActorID != domain.LocalUser || e.TriggerMessageID != "" && e.TriggerMessageID != e.MessageID {
			return domain.PreconditionFailed
		}
		return nil
	}
	parent, err := r.Delivery(e.Scope, parentDelivery)
	if err != nil {
		return err
	}
	if parent.RecipientMemberID != e.ActorID || parent.MessageID != e.TriggerMessageID {
		return domain.PreconditionFailed
	}
	if e.Route.TaskTurnID != "" {
		turn, err := r.Turn(e.Route.TaskTurnID)
		if err != nil {
			return err
		}
		if turn.Scope != e.Scope || turn.MemberID != e.ActorID || turn.DeliveryID != parent.ID {
			return domain.PreconditionFailed
		}
	}
	return nil
}
