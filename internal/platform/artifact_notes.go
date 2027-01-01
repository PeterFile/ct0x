package platform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"agentworkspace/internal/contextpack"
	"agentworkspace/internal/domain"
	"agentworkspace/internal/remote"
)

func (s *Service) ArtifactNotes(ctx context.Context, project, artifact domain.ID, q domain.PageQuery) (domain.Page[domain.ArtifactNote], error) {
	if remote.DeviceID(ctx) != "" {
		return domain.Page[domain.ArtifactNote]{}, domain.Forbidden
	}
	return view(ctx, s, func(r domain.Reader) (domain.Page[domain.ArtifactNote], error) {
		if err := requireActiveScope(r, domain.Scope{ProjectID: project}); err != nil {
			return domain.Page[domain.ArtifactNote]{}, err
		}
		return listArtifactNotes(r, project, domain.ArtifactNoteQuery{PageQuery: q, ArtifactID: artifact})
	})
}

func listArtifactNotes(r domain.Reader, project domain.ID, q domain.ArtifactNoteQuery) (domain.Page[domain.ArtifactNote], error) {
	page, err := r.ArtifactNotes(project, q)
	if err != nil {
		return page, err
	}
	progress := map[domain.ID]domain.ArtifactFeedbackProgress{}
	for i := range page.Items {
		n := &page.Items[i]
		if n.MessageID == "" {
			continue
		}
		p, ok := progress[n.MessageID]
		if !ok {
			p, err = r.ArtifactFeedbackProgress(n.Version.Scope, n.MessageID)
			if err != nil {
				return domain.Page[domain.ArtifactNote]{}, err
			}
			progress[n.MessageID] = p
		}
		n.Progress = artifactProgress(p)
		switch n.State {
		case domain.ArtifactNoteReported:
			n.Progress = "已修改，待复核"
		case domain.ArtifactNoteResolved:
			n.Progress = "已解决"
		case domain.ArtifactNoteIgnored:
			n.Progress = "已忽略"
		}
		if n.ResultRunID == "" {
			n.ResultRunID = p.RunID
		}
		if n.Reason == "" && (p.Delivery == domain.DeliveryFailed || p.Wakeup == domain.WakeupSuppressed || p.RunState != domain.RunSucceeded) {
			if !strings.ContainsAny(p.Failure, "/\\\r\n\x00") && len(p.Failure) <= 512 {
				n.Reason = p.Failure
			}
			if n.Reason == "" {
				switch p.RunState {
				case domain.RunUnknown:
					n.Reason = "退出情况尚未确认，请先核对原运行"
				case domain.RunAborted, domain.RunTruncated, domain.RunAbortedAfterCrash:
					n.Reason = "本轮中断，未核实全部修改"
				case domain.RunFailed, domain.RunNotStarted, domain.RunFailedReconciled:
					n.Reason = "本轮无法完成，请查看原运行记录"
				}
			}
		}
	}
	return page, nil
}

func artifactProgress(p domain.ArtifactFeedbackProgress) string {
	switch {
	case p.Wakeup == domain.WakeupSuppressed:
		return "已停止投递"
	case p.Wakeup == domain.WakeupPending:
		return "等待执行"
	case p.Delivery == domain.DeliveryFailed:
		return "投递失败"
	}
	switch p.RunState {
	case domain.RunStarting, domain.RunRunning:
		if p.Accepted {
			return "已接收，正在处理"
		}
		return "已启动，等待接收"
	case domain.RunSucceeded:
		if p.Accepted {
			return "运行结束，尚未核实本条修改"
		}
		return "运行结束，缺少接收回执"
	case domain.RunFailed, domain.RunFailedReconciled, domain.RunNotStarted:
		return "执行失败"
	case domain.RunUnknown:
		return "执行结果待核对"
	case domain.RunCancelRequested:
		return "正在停止"
	case domain.RunAborted, domain.RunAbortedAfterCrash, domain.RunTruncated:
		return "执行中断"
	}
	return "已提交"
}

func validArtifactAnchor(a domain.ArtifactAnchor) bool {
	switch a.Kind {
	case "file", "text", "line", "paragraph", "page", "element", "point", "region", "cell", "row", "column", "range", "sheet", "node", "edge", "slide", "time", "notebook":
	default:
		return false
	}
	body, err := json.Marshal(a)
	if err != nil || len(body) > 16<<10 || strings.TrimSpace(a.Label) == "" || strings.ContainsRune(a.Label, 0) {
		return false
	}
	if min(a.Line, a.EndLine, a.Page, a.Row, a.Col, a.EndRow, a.EndCol) < 0 ||
		a.EndLine != 0 && a.EndLine < a.Line || a.EndRow != 0 && a.EndRow < a.Row || a.EndCol != 0 && a.EndCol < a.Col {
		return false
	}
	if a.Kind == "time" && a.Start == nil || a.Start != nil && *a.Start < 0 || a.End != nil && (a.Start == nil || *a.End < *a.Start) {
		return false
	}
	for _, v := range []*float64{a.X, a.Y, a.Width, a.Height} {
		if v != nil && (*v < 0 || *v > 1) {
			return false
		}
	}
	if (a.X == nil) != (a.Y == nil) || (a.Width == nil) != (a.Height == nil) {
		return false
	}
	if a.Kind == "point" && a.X == nil || a.Kind == "region" && a.Width == nil {
		return false
	}
	return a.Width == nil || a.X != nil && *a.Width > 0 && *a.Height > 0 && *a.X+*a.Width <= 1.000001 && *a.Y+*a.Height <= 1.000001
}

func validateNoteAction(in domain.ArtifactNoteAction) error {
	if len(in.Body) > 8192 || len(in.Instruction) > 8192 || strings.IndexByte(in.Body, 0) >= 0 || strings.IndexByte(in.Instruction, 0) >= 0 ||
		!utf8.ValidString(in.Body) || !utf8.ValidString(in.Instruction) {
		return domain.Problem{Code: domain.Invalid, Message: "批注和整体说明各限 8192 个 UTF-8 字节"}
	}
	if len(in.Items) > 500 {
		return domain.Problem{Code: domain.Invalid, Message: "每次最多处理 500 条意见"}
	}
	if in.Anchor != nil && !validArtifactAnchor(*in.Anchor) {
		return domain.Problem{Code: domain.Invalid, Message: "批注位置无效或超过 16 KiB，请缩小选区"}
	}
	if in.Action != "submit" && in.Instruction != "" {
		return domain.Invalid
	}
	if in.Action != "create" && (in.VersionID != "" || in.ParentID != "" || len(in.Items) == 0) {
		return domain.Invalid
	}
	switch in.Action {
	case "create":
		if len(in.Items) != 0 || in.Anchor == nil || in.VersionID == "" || strings.TrimSpace(in.Body) == "" {
			return domain.Invalid
		}
	case "edit":
		if len(in.Items) != 1 || strings.TrimSpace(in.Body) == "" {
			return domain.Invalid
		}
	case "submit", "delete", "resolve", "ignore":
		if in.Body != "" || in.Anchor != nil {
			return domain.Invalid
		}
	default:
		return domain.Invalid
	}
	return nil
}

type noteReceipt struct {
	IDs     []domain.ID `json:"ids"`
	BatchID domain.ID   `json:"batch_id,omitempty"`
}

func (s *Service) ChangeArtifactNotes(ctx context.Context, project domain.ID, in domain.ArtifactNoteAction, m domain.Mutation) (domain.ArtifactNoteResult, error) {
	var empty domain.ArtifactNoteResult
	if remote.DeviceID(ctx) != "" {
		return empty, domain.Forbidden
	}
	if err := validateNoteAction(in); err != nil {
		return empty, err
	}
	receipt, err := guardedMutation(ctx, s, "artifact_notes", domain.LocalUser, project, m, func(tx domain.Transaction) error {
		return requireActiveScope(tx, domain.Scope{ProjectID: project})
	}, func(tx domain.Transaction, events *[]domain.Event) (noteReceipt, error) {
		if in.Action == "create" {
			return newArtifactNote(tx, project, in)
		}
		return s.changeArtifactNotes(tx, events, project, in)
	})
	if err != nil {
		return empty, err
	}
	if len(receipt.IDs) == 0 {
		return domain.ArtifactNoteResult{Items: []domain.ArtifactNote{}}, nil
	}
	return view(ctx, s, func(r domain.Reader) (domain.ArtifactNoteResult, error) {
		page, err := listArtifactNotes(r, project, domain.ArtifactNoteQuery{IDs: receipt.IDs})
		if err != nil {
			return empty, err
		}
		if len(page.Items) != len(receipt.IDs) {
			return empty, domain.NotFound
		}
		return domain.ArtifactNoteResult{BatchID: receipt.BatchID, Items: page.Items}, nil
	})
}

func newArtifactNote(tx domain.Transaction, project domain.ID, in domain.ArtifactNoteAction) (noteReceipt, error) {
	v, err := tx.ArtifactVersion(project, in.VersionID)
	if err != nil {
		return noteReceipt{}, err
	}
	if in.ParentID != "" {
		parent, err := tx.ArtifactNotes(project, domain.ArtifactNoteQuery{IDs: []domain.ID{in.ParentID}})
		if err != nil {
			return noteReceipt{}, err
		}
		if len(parent.Items) != 1 || parent.Items[0].ArtifactID != v.ArtifactID || parent.Items[0].State == domain.ArtifactNoteDraft {
			return noteReceipt{}, domain.Invalid
		}
	}
	at := now()
	n := domain.ArtifactNote{ArtifactNoteRef: domain.ArtifactNoteRef{ID: newID(), Revision: 1}, VersionID: v.ID,
		Anchor: *in.Anchor, Body: in.Body, State: domain.ArtifactNoteDraft, ParentID: in.ParentID, CreatedAt: at, UpdatedAt: at}
	return noteReceipt{IDs: []domain.ID{n.ID}}, tx.SaveArtifactNote(n)
}

func (s *Service) changeArtifactNotes(tx domain.Transaction, events *[]domain.Event, project domain.ID, in domain.ArtifactNoteAction) (noteReceipt, error) {
	var receipt noteReceipt
	revisions := make(map[domain.ID]int, len(in.Items))
	for _, item := range in.Items {
		if item.ID == "" || item.Revision <= 0 || revisions[item.ID] != 0 {
			return receipt, domain.Invalid
		}
		revisions[item.ID] = item.Revision
		receipt.IDs = append(receipt.IDs, item.ID)
	}
	page, err := tx.ArtifactNotes(project, domain.ArtifactNoteQuery{IDs: receipt.IDs})
	if err != nil {
		return receipt, err
	}
	if len(page.Items) != len(in.Items) {
		return receipt, domain.NotFound
	}
	for _, n := range page.Items {
		draft := n.State == domain.ArtifactNoteDraft
		sent := n.State == domain.ArtifactNoteSubmitted || n.State == domain.ArtifactNoteReported
		valid := draft && in.Action != "resolve" || sent && (in.Action == "resolve" || in.Action == "ignore")
		if !valid || revisions[n.ID] != n.Revision {
			return receipt, domain.Problem{Code: domain.Conflict, Message: "批注内容或状态已变化，请刷新后核对"}
		}
	}
	if in.Action == "submit" {
		receipt.BatchID = newID()
		if err := s.dispatchFeedback(tx, events, project, receipt.BatchID, in.Instruction, page.Items); err != nil {
			return receipt, err
		}
	}
	for _, n := range page.Items {
		switch in.Action {
		case "delete":
			if err := tx.DeleteArtifactNote(n.ArtifactNoteRef); err != nil {
				return receipt, err
			}
			receipt.IDs = nil
			continue
		case "edit":
			n.Body = in.Body
			if in.Anchor != nil {
				n.Anchor = *in.Anchor
			}
		case "submit":
			n.State = domain.ArtifactNoteSubmitted
		case "resolve":
			n.State = domain.ArtifactNoteResolved
		case "ignore":
			n.State = domain.ArtifactNoteIgnored
		}
		n.Revision++
		n.UpdatedAt = now()
		if err := tx.SaveArtifactNote(n); err != nil {
			return receipt, err
		}
	}
	if in.Action == "resolve" || in.Action == "ignore" {
		if err := withdrawClosedFeedback(tx, events, page.Items); err != nil {
			return receipt, err
		}
	}
	return receipt, nil
}

func withdrawClosedFeedback(tx domain.Transaction, events *[]domain.Event, notes []domain.ArtifactNote) error {
	seen := map[domain.ID]bool{}
	for _, n := range notes {
		if n.MessageID == "" || seen[n.MessageID] {
			continue
		}
		seen[n.MessageID] = true
		p, err := tx.ArtifactFeedbackProgress(n.Version.Scope, n.MessageID)
		if err != nil {
			return err
		}
		if p.NeedsWork || p.Wakeup != domain.WakeupPending || p.Delivery != domain.DeliveryQueued || p.RunID != "" {
			continue
		}
		w, err := tx.Wakeup(p.WakeupID)
		if err != nil {
			return err
		}
		if w.AttemptID != "" || w.RetryOfTurnID != "" || w.RetryCount != 0 {
			continue
		}
		if err := suppressWake(tx, events, w); err != nil {
			return err
		}
		emit(events, domain.EventDelivery, w.Scope, w.DeliveryID)
		if w.TaskID != "" {
			if err := completeTaskIfReady(tx, events, w.Scope, w.TaskID); err != nil {
				return err
			}
		}
	}
	return nil
}

const artifactRequestPrefix = "请按产物批注修改当前文件"

type feedbackTarget struct {
	domain.Scope
	task   domain.ID
	member domain.ID
}

func (s *Service) dispatchFeedback(tx domain.Transaction, events *[]domain.Event, project, batch domain.ID, instruction string, notes []domain.ArtifactNote) error {
	groups := map[feedbackTarget][]int{}
	heads := map[domain.ID]domain.ArtifactVersion{}
	for i, n := range notes {
		v := n.Version
		head, ok := heads[n.ArtifactID]
		if !ok {
			var err error
			head, err = artifactCurrent(tx, project, n.ArtifactID, "")
			if err != nil {
				return err
			}
			heads[n.ArtifactID] = head
		}
		if v.Attribution == "conflict" || head.Attribution == "conflict" {
			return domain.Problem{Code: domain.PreconditionFailed, Message: "文件存在未核实的并发修改，请先核对变更"}
		}
		notes[i].CurrentVersionID = head.ID
		target := feedbackTarget{Scope: v.Scope, task: v.TaskID, member: v.MemberID}
		if target.task == "" {
			target.task = v.TriggerSubareaID
		}
		if target.task == "" {
			target.task = v.SubareaID
		}
		if target.task != "" {
			task, err := tx.Task(v.Scope, target.task)
			if err != nil {
				return err
			}
			if v.RepositoryID != "" && len(task.RepositoryIDs) > 0 && !slices.Contains(task.RepositoryIDs, v.RepositoryID) {
				return domain.Forbidden
			}
			target.member = task.AssigneeMemberID
		}
		if target.member == "" {
			return domain.PreconditionFailed
		}
		groups[target] = append(groups[target], i)
	}
	for target, indices := range groups {
		setup, err := s.channelSetup(tx, target.Scope)
		if err != nil {
			return err
		}
		member, err := tx.Member(target.Scope, target.member)
		if err != nil {
			return err
		}
		eligible, err := eligibleWorker(tx, target.Scope, setup.policy, target.task)
		if err != nil {
			return err
		}
		if !eligible(member) {
			return domain.Problem{Code: domain.PreconditionFailed, Message: "原执行成员已不可用，请核对成员和任务权限"}
		}
		parts := [][]int{indices}
		if !memberAllowsTool(member, domain.ToolReadAttachment) || !s.supportsMCPTools(s.nodeProviderStatus(setup.node, member.ProviderID)) {
			parts = splitFeedback(indices, notes, heads)
		}
		for i, part := range parts {
			if err := queueFeedback(tx, events, target, domain.ArtifactFeedbackGroup{Scope: target.Scope, BatchID: batch, TaskID: target.task, MemberID: target.member, Instruction: instruction, Part: i + 1, Parts: len(parts)}, notes, part); err != nil {
				return err
			}
		}
	}
	return nil
}

func splitFeedback(indices []int, notes []domain.ArtifactNote, heads map[domain.ID]domain.ArtifactVersion) [][]int {
	var parts [][]int
	start, used := 0, 0
	for i, id := range indices {
		n := notes[id]
		item, _ := contextpack.MarshalPrompt(reworkItem{ID: n.ID, Body: n.Body, Anchor: n.Anchor, Reviewed: n.Version, Current: heads[n.ArtifactID], Submitted: n.CurrentVersionID})
		if i > start && used+len(item) > 24<<10 {
			parts = append(parts, indices[start:i])
			start, used = i, 0
		}
		used += len(item)
	}
	return append(parts, indices[start:])
}

func queueFeedback(tx domain.Transaction, events *[]domain.Event, target feedbackTarget, group domain.ArtifactFeedbackGroup, notes []domain.ArtifactNote, indices []int) error {
	content := fmt.Sprintf("%s，共 %d 条意见。返工批次 %s", artifactRequestPrefix, len(indices), group.BatchID)
	if group.Parts > 1 {
		content += fmt.Sprintf("，第 %d/%d 组", group.Part, group.Parts)
	}
	var message domain.ID
	if target.task != "" {
		if _, err := tx.ActivePublicationRequest(target.Scope, target.task); err == nil {
			return domain.Problem{Code: domain.PreconditionFailed, Message: "该任务仍有待执行的发布请求。请先核对原发布状态，再提交返工，批注已保留。"}
		} else if !errors.Is(err, domain.NotFound) {
			return err
		}
		if err := validateTaskInputSize(content); err != nil {
			return err
		}
		input, err := addWorkInput(tx, events, target.Scope, target.task, domain.WorkInput{Content: content}, domain.Message{})
		if err != nil {
			return err
		}
		if input.WorkerMemberID != target.member {
			return domain.PreconditionFailed
		}
		message = input.SourceMessageID
	} else {
		result, err := sendMessage(tx, events, target.Scope, domain.MessageInput{Content: content, RecipientMemberIDs: []domain.ID{target.member}}, domain.LocalUser, domain.SourceUser)
		if err != nil {
			return err
		}
		if err := queueChatMessage(tx, events, result.Message, target.member); err != nil {
			return err
		}
		message = result.Message.ID
	}
	group.MessageID = message
	if err := tx.InsertArtifactGroup(group); err != nil {
		return err
	}
	for _, i := range indices {
		notes[i].MessageID = message
	}
	return nil
}

var artifactTargetChanged = domain.Problem{Code: domain.PreconditionFailed, Message: "文件已删除、移至其他来源或由同名文件替代。意见已保留，请先核对目标再提交。"}

func artifactCurrent(r domain.Reader, project, artifact domain.ID, predecessor string) (domain.ArtifactVersion, error) {
	head, err := r.ArtifactFeedbackTarget(project, artifact, predecessor)
	if errors.Is(err, domain.NotFound) {
		return domain.ArtifactVersion{}, artifactTargetChanged
	}
	return head, err
}
