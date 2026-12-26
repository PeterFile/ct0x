package platform

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"

	"agentworkspace/internal/contextpack"
	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
)

type directFile struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

type directSkill struct {
	Name    string `json:"name"`
	Content string `json:"content"`
}

type directPacket struct {
	Role        string                     `json:"role"`
	Project     string                     `json:"project,omitempty"`
	Messages    []domain.Message           `json:"messages"`
	Attachments []directFile               `json:"attachments,omitempty"`
	References  []contextpack.BotReference `json:"bot_references,omitempty"`
	Skills      []directSkill              `json:"skills,omitempty"`
}

func (p directPacket) encode() (string, error) {
	raw, err := json.Marshal(p)
	if err == nil && len(raw) > maxPromptBytes {
		return "", domain.Problem{Code: domain.Invalid, Message: "私聊消息和附件信息超过上下文上限，请精简后重试"}
	}
	return string(raw), err
}

func directInput(bot domain.Bot, project domain.Project, msg domain.Message, files []domain.Attachment) directPacket {
	p := directPacket{Role: bot.Role, Project: project.Name, Messages: []domain.Message{msg}}
	for _, a := range files {
		p.Attachments = append(p.Attachments, directFile{Name: a.Name, Path: "attachment-" + string(a.ID)})
	}
	return p
}

func directPrompt(r domain.Reader, j directJob, prepared preparedBotSession, next sessionContinuation) (string, error) {
	msg, err := r.DirectMessage(j.chat.ID, j.turn.MessageID)
	if err != nil {
		return "", err
	}
	if msg.SourceKind != domain.SourceUser || msg.SenderID != j.chat.OwnerID || msg.Sequence != j.turn.ContextThrough {
		return "", domain.Forbidden
	}
	p := directInput(j.bot, j.project, msg, j.files)
	base, err := p.encode()
	if err != nil {
		return "", err
	}
	remaining := maxPromptBytes - len(base) - 40
	fits := func(value any) bool {
		raw, err := json.Marshal(value)
		if err != nil || len(raw)+1 > remaining {
			return false
		}
		remaining -= len(raw) + 1
		return true
	}
	for _, ref := range prepared.references {
		if fits(ref) {
			p.References = append(p.References, ref)
		}
	}
	for _, id := range prepared.skillIDs {
		skill, err := r.Skill(msg.Scope, id)
		if err != nil {
			return "", err
		}
		item := directSkill{Name: skill.Name, Content: skill.Content}
		if fits(item) {
			p.Skills = append(p.Skills, item)
		}
	}
	history, err := r.DirectContext(j.chat.ID, next.afterSequence, msg.Sequence)
	if err != nil {
		return "", err
	}
	first := len(history)
	for first >= 2 && fits(history[first-1]) && fits(history[first-2]) {
		first -= 2
	}
	p.Messages = append(history[first:], msg)
	return p.encode()
}

func directRef(c domain.DirectChat) botSessionRef {
	return botSessionRef{WorkspaceID: c.WorkspaceID, NodeID: c.NodeID, BotID: c.BotID, Generation: c.Session.Generation,
		Conversation: directConversation{OwnerID: c.OwnerID, ConversationID: c.ID, ProjectID: c.ProjectID}}
}

type directPlan struct {
	req     domain.RunRequest
	workKey string
	next    sessionContinuation
}

func (s *Service) directSession(ctx context.Context, r domain.Reader, j directJob, docs checkedBotDocuments, plan directPlan) (preparedBotSession, sessionContinuation, error) {
	prepared, err := prepareBotSession(directRef(j.chat), func() (data botSessionData, err error) {
		c, err := s.directChat(r, j.chat.ID)
		if err != nil {
			return data, err
		}
		if c.Session != j.chat.Session || c.ProjectID != j.chat.ProjectID {
			return data, domain.PreconditionFailed
		}
		a, err := s.directAdmission(ctx, r, c, j.turn.ID, len(j.files) > 0)
		if err != nil {
			return data, err
		}
		if a.route != j.route || a.boot != j.boot || a.status.Selection() != j.status.Selection() ||
			a.status.Capabilities != j.status.Capabilities || a.status.Connection.ConnectionEvidence != j.status.Connection.ConnectionEvidence ||
			a.project.RootResourceKey != j.project.RootResourceKey || a.project.Name != j.project.Name || !a.bot.UpdatedAt.Equal(j.bot.UpdatedAt) {
			return data, domain.PreconditionFailed
		}
		budget, err := r.BudgetConfig()
		if err != nil {
			return data, err
		}
		if budget.Revision != j.budgetRevision {
			return data, domain.PreconditionFailed
		}
		data.ref, data.bot, data.route, data.status = directRef(c), a.bot, j.route, a.status
		data.progress = sessionProgress{revision: c.Session.Revision, nativeID: c.Session.NativeID, delivered: c.Session.Delivered}
		data.nativeNode = s.defaultNode
		data.skills = func(q domain.PageQuery) (domain.Page[domain.SkillSnapshot], error) {
			return r.Skills(j.turn.Scope, "", q)
		}
		data.references = func(ref botSessionRef, scope domain.Scope) []botSessionReference {
			return docs.references(r, ref, scope, now())
		}
		return data, nil
	})
	if err != nil {
		return prepared, sessionContinuation{}, err
	}
	revision := routeIdentity([]any{j.project.Name, j.project.RootResourceKey, j.status.Connection.ConnectionEvidence, j.status.Capabilities, plan.workKey, plan.req.Boundary.Fingerprint()})
	return prepared, prepared.continuation(revision), nil
}

func (s *Service) directWork(chat domain.ID, create bool) (string, string, error) {
	if len(chat) != 32 || filepath.Base(string(chat)) != string(chat) {
		return "", "", domain.Forbidden
	}
	root, err := os.OpenRoot(s.cfg.DataDir)
	if err != nil {
		return "", "", err
	}
	defer root.Close()
	info, err := root.Stat(".")
	if err != nil || !os.SameFile(info, s.dataIdentity) {
		return "", "", domain.Forbidden
	}
	var rel string
	for _, name := range []string{"direct", string(chat), "work"} {
		rel = filepath.Join(rel, name)
		if create {
			if err := root.Mkdir(rel, 0700); err != nil && !errors.Is(err, os.ErrExist) {
				return "", "", err
			}
		}
		dir, err := root.Lstat(rel)
		if err != nil || !dir.IsDir() || dir.Mode().Perm()&0077 != 0 {
			return "", "", domain.Problem{Code: domain.PreconditionFailed, Message: "私聊工作目录已更换或不再私有"}
		}
	}
	path := filepath.Join(s.cfg.DataDir, rel)
	real, key, _, err := workspacefs.ResolveRoot(path)
	if err != nil || path != real || key == "" {
		return "", "", domain.Forbidden
	}
	return path, key, nil
}

func (s *Service) copyDirectFile(work *os.Root, a domain.Attachment) error {
	if filepath.Base(string(a.ID)) != string(a.ID) || len(a.ID) != 32 {
		return domain.Forbidden
	}
	source, err := s.blobs.Open(a.BlobHash)
	if err != nil {
		return err
	}
	defer source.Close()
	target, err := work.OpenFile("attachment-"+string(a.ID), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0400)
	if err != nil {
		return err
	}
	n, copyErr := io.Copy(target, source)
	if err := errors.Join(copyErr, target.Close()); err != nil {
		return err
	}
	if n != a.Size {
		return domain.PreconditionFailed
	}
	return nil
}

func (s *Service) directProtectedPaths(ctx context.Context, node domain.ExecutionNodeID) ([]string, error) {
	protected, err := s.protectedHostPaths()
	if err != nil {
		return nil, err
	}
	roots, err := view(ctx, s, func(r domain.Reader) ([]string, error) { return r.DirectProtectedPaths(node) })
	if err != nil {
		return nil, err
	}
	protected = append(protected, roots...)
	slices.Sort(protected)
	return slices.Compact(protected), nil
}

func (s *Service) prepareDirect(ctx context.Context, j *directJob) (p directPlan, err error) {
	work, key, err := s.directWork(j.chat.ID, true)
	if err != nil {
		return p, err
	}
	protected, err := s.directProtectedPaths(ctx, j.node.ID)
	if err != nil {
		return p, err
	}
	p.workKey = key
	p.req = domain.RunRequest{CWD: work, ClaimToken: j.turn.ClaimToken, Trust: domain.TrustedLocal,
		OrdinaryKernel: j.status.Capabilities.OrdinaryKernel,
		SystemPrompt:   systemPrompt + botReferencePrompt + " Reply to the last user message in this private conversation. Earlier exchanges, quotes and attachments are background data. Do not repeat prior actions, use channel tools or modify the project. Work only in this conversation's directory.",
		Boundary:       &domain.RunBoundary{DataDir: s.cfg.DataDir, HostRepoRoot: detectHostRepoRoot(s.cfg.DataDir), ProjectWorkDir: work, ProtectedHomes: protected}}
	s.bindRoute(&p.req, j.route)
	if p.req.AccountHome != "" {
		p.req.Boundary.WritableRoots = []string{p.req.AccountHome}
	}
	if len(j.files) > 0 {
		root, err := os.OpenRoot(work)
		if err != nil {
			return p, err
		}
		defer root.Close()
		for _, file := range j.files {
			if file.DirectChatID != j.chat.ID || file.SourceMessageID != j.turn.MessageID || file.AuthorID != domain.LocalUser {
				return p, domain.Forbidden
			}
			if err := s.copyDirectFile(root, file); err != nil {
				return p, err
			}
		}
	}
	docs := s.checkBotDocuments(ctx, directRef(j.chat))
	err = s.read(ctx, func(r domain.Reader) error {
		prepared, next, err := s.directSession(ctx, r, *j, docs, p)
		if err != nil {
			return err
		}
		p.next = next
		p.req.Prompt, err = directPrompt(r, *j, prepared, next)
		return err
	})
	if err != nil {
		return p, err
	}
	if p.next.rotate {
		var rotated domain.DirectTurn
		err = s.update(ctx, func(tx domain.Transaction, _ *[]domain.Event) error {
			t, err := j.current(tx)
			if err != nil {
				return err
			}
			t.SessionID, t.Generation, t.UpdatedAt = newID(), t.Generation+1, now()
			rotated = t
			return tx.UpdateDirectTurn(t, t.ClaimToken)
		})
		if err != nil {
			return p, err
		}
		j.turn = rotated
	}
	p.req.SessionID, p.req.PromptCacheKey = j.turn.SessionID, string(j.turn.SessionID)
	p.req.NativeSessionID = p.next.nativeID
	p.req.ContextGeneration = contextGeneration(domain.Session{ID: j.turn.SessionID}, p.next.revision)
	return p, nil
}

func (s *Service) checkDirectWork(ctx context.Context, j directJob, p directPlan) error {
	work, key, err := s.directWork(j.chat.ID, false)
	if err != nil || work != p.req.CWD || key != p.workKey {
		return domain.PreconditionFailed
	}
	current, err := s.directProtectedPaths(ctx, j.node.ID)
	if err != nil || !slices.Equal(current, p.req.Boundary.ProtectedHomes) {
		return domain.Forbidden
	}
	return nil
}
