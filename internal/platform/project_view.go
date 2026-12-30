package platform

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
)

type projectMode uint8

const (
	originalProject projectMode = iota
	independentView
	discussionView
)

type projectRunView struct {
	mode                        projectMode
	dir, source, work, recovery workspacefs.NativeInventoryRoot
	files                       *workspacefs.ProjectView
	setupErr                    error
}

func chatProjectMode(r domain.Reader, w domain.Wakeup, trigger domain.Message) (projectMode, error) {
	if trigger.SubareaID != "" || trigger.TaskID != "" {
		return originalProject, nil
	}
	blocked, err := chatWorkBlocked(r, trigger)
	if err != nil || blocked || discussionFor(w, trigger) != publicChat {
		return discussionView, err
	}
	if w.Reason == independentReply {
		_, body := independentBody(trigger)
		if independentSpeech(body) {
			return discussionView, nil
		}
		return independentView, nil
	}
	for q := (domain.PageQuery{Limit: 20}); ; {
		team, err := r.Members(w.Scope, q)
		if err != nil {
			return originalProject, err
		}
		for _, m := range team.Items {
			if m.TaskID == "" && m.ID != w.MemberID {
				return independentView, nil
			}
		}
		if team.NextCursor == "" {
			return originalProject, nil
		}
		q.Before = team.NextCursor
	}
}

func (s *Service) createProjectViewDirs(t domain.Turn, project domain.Project, v *projectRunView) error {
	if _, err := checkedNodeRoot(localNodeRoot, project.RootPath, project.RootResourceKey); err != nil {
		return err
	}
	v.source = workspacefs.NativeInventoryRoot{Path: project.RootPath, ResourceKey: project.RootResourceKey}
	if containsPath(project.RootPath, s.cfg.DataDir) || containsPath(s.cfg.DataDir, project.RootPath) {
		return domain.Problem{Code: domain.Forbidden, Message: "项目目录与工作台私有数据重叠"}
	}
	parent := filepath.Join(s.cfg.DataDir, "parallel")
	if err := os.Mkdir(parent, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	info, err := os.Lstat(parent)
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
		return domain.PreconditionFailed
	}
	makeDir := func(path string, root *workspacefs.NativeInventoryRoot) error {
		if err := os.Mkdir(path, 0700); err != nil {
			return err
		}
		dir, err := localNodeRoot(path)
		if err != nil || dir.Path != path {
			return domain.PreconditionFailed
		}
		root.Path, root.ResourceKey = path, dir.ResourceKey
		return nil
	}
	if err := makeDir(filepath.Join(parent, string(t.ID)), &v.dir); err != nil {
		return err
	}
	if err := makeDir(filepath.Join(v.dir.Path, "work"), &v.work); err != nil {
		return err
	}
	return makeDir(filepath.Join(v.dir.Path, "recovery"), &v.recovery)
}

func (v projectRunView) check() error {
	for _, root := range []workspacefs.NativeInventoryRoot{v.dir, v.work, v.recovery} {
		dir, err := checkedNodeRoot(localNodeRoot, root.Path, root.ResourceKey)
		if err != nil || dir.Identity.Mode().Perm() != 0700 {
			return domain.PreconditionFailed
		}
	}
	return nil
}

func (v projectRunView) remove() {
	if v.dir.Path == "" {
		return
	}
	if v.check() != nil || os.RemoveAll(v.dir.Path) != nil {
		slog.Warn("未清理本轮项目副本，请核对目录身份", "turn_id", filepath.Base(v.dir.Path))
	}
}

func (s *Service) prepareProjectView(ctx context.Context, job *run) error {
	v := &job.view
	if v.setupErr != nil {
		return v.setupErr
	}
	if err := s.validateNativeInventoryRoots([]workspacefs.NativeInventoryRoot{v.source}); err != nil {
		return err
	}
	if _, err := checkedNodeRoot(localNodeRoot, v.source.Path, v.source.ResourceKey); err != nil {
		return err
	}
	if err := v.check(); err != nil {
		return err
	}
	var err error
	job.preexisting, v.work.Protected, err = workspacefs.ProjectViewInputs(ctx, v.source.Path)
	if err != nil {
		return domain.Problem{Code: domain.PreconditionFailed, Message: "无法核实项目已有的 Git 改动，未启动本轮操作"}
	}
	v.files, err = workspacefs.PrepareProjectView(ctx, v.source, v.work, v.recovery.Path)
	if err != nil {
		return domain.Problem{Code: domain.PreconditionFailed, Message: "无法建立完整的项目副本，请核对目录身份、文件大小和存储空间"}
	}
	return nil
}

type projectEdits struct {
	files   []domain.FileChange
	partial bool
	scanErr error
}

func (job run) finishProjectView(ctx context.Context, tx domain.Transaction, events *[]domain.Event, t *domain.Turn, edits projectEdits) (domain.RunChanges, error) {
	var changes domain.RunChanges
	v := job.view
	if t.CancelRequestedAt != nil {
		t.State, t.Receipt.State, t.Receipt.Text = domain.RunAborted, domain.RunAborted, ""
		return changes, nil
	}
	if err := checkRunAuthorization(tx, job); err != nil {
		if !errors.Is(err, domain.PreconditionFailed) && !errors.Is(err, domain.Forbidden) && !errors.Is(err, domain.NotFound) {
			return changes, err
		}
		t.State, t.Receipt.State, t.Receipt.Text = domain.RunFailed, domain.RunFailed, ""
		t.Reason = "成员资格已变更，本轮未向项目写入文件"
		t.Receipt.Reason = t.Reason
		return changes, nil
	}
	if v.mode == discussionView {
		return changes, nil
	}
	claims, err := tx.Claims(t.ID)
	if err != nil {
		return changes, err
	}
	if t.AcceptedAt == nil || v.files == nil || t.Scope != job.turn.Scope || t.MemberID != job.member.ID ||
		t.WakeupID != job.wakeup.ID || len(claims) != 1 || claims[0].Key != v.work.ResourceKey ||
		claims[0].MemberID != t.MemberID || claims[0].NodeID != job.project.NodeID || claims[0].Scope != t.Scope {
		return changes, domain.PreconditionFailed
	}

	changes = domain.RunChanges{Scope: t.Scope, RunID: t.ID, MemberID: t.MemberID, Source: "native", Partial: edits.partial}
	var issues, installed []string
	versions := make(map[string]string)
	conflicts := make(map[string]domain.ID)
	switch {
	case v.check() != nil:
		issues = append(issues, "副本或恢复目录身份变化，未写入项目")
		edits.files = nil
	case errors.Is(edits.scanErr, workspacefs.ErrNativeInventoryIncomplete):
		issues = append(issues, "副本中存在无法核实的路径，已保留原文件")
	case edits.scanErr != nil:
		issues = append(issues, "无法完整核对项目副本，请检查目录身份、文件类型和大小")
		edits.files = nil
	}
	var writers map[string]domain.ProjectFileVersion
	if len(edits.files) != 0 {
		writers, err = tx.ProjectVersionWriters(*t)
		if err != nil {
			return domain.RunChanges{}, err
		}
		journals, err := tx.RelatedProjectJournals(*t)
		if err != nil {
			return domain.RunChanges{}, err
		}
		for _, peer := range journals {
			work := workspacefs.NativeInventoryRoot{Path: peer.ResolvedRoot, ResourceKey: peer.ResourceKey}
			recovery := filepath.Join(filepath.Dir(work.Path), "recovery")
			recorded, err := workspacefs.RecordedProjectEdits(work, recovery, edits.files)
			if err != nil {
				issues = append(issues, "无法核对同一要求下其他成员的写入记录")
				edits.files = nil
				break
			}
			for _, name := range recorded {
				conflicts[name] = peer.TurnID
			}
		}
	}
	for _, file := range edits.files {
		name := strconv.Quote(file.Path)
		prior, known := writers[file.Path]
		var issue string
		before, after, err := v.files.Read(ctx, file.Path)
		switch {
		case file.Attribution == "conflict" || edits.scanErr != nil && file.Type == "delete":
			issue = "删除或移动的去向未核实"
		case err != nil || v.check() != nil:
			issue = "无法核实基线、成员版本或移动目标"
		case conflicts[file.Path] != "":
			issue = "同一要求已有这份文件的写入记录，缺少完成回执，已保留当前版本"
		case known && prior.Version == before.Version():
			conflicts[file.Path] = prior.RunID
			issue = fmt.Sprintf("%s已在本轮先写入这个文件，保留两个版本供核对", prior.MemberName)
		case known && prior.BeforeStart:
			conflicts[file.Path] = prior.RunID
			issue = "同一要求下写入的文件随后又有变化，无法确认当前版本的来源，已保留原文件"
		case file.Preexisting != nil && *file.Preexisting:
			issue = "原有未提交、暂存或未跟踪的文件受到保护"
		default:
			edit := workspacefs.ProjectEdit{Path: file.Path, Before: before, After: after}
			result, err := workspacefs.ApplyProjectEdit(ctx, v.source, edit, v.recovery.Path)
			if err != nil {
				if result.Applied || errors.Is(err, workspacefs.ErrProjectApplyUnknown) {
					return domain.RunChanges{}, err
				}
				issue = "当前版本与本轮修改冲突，无法安全合并"
				if file.Type == "add" && result.Current != nil {
					issue = "项目中已有同名文件，保留两个版本"
				}
				if known && result.Current != nil && result.Current.Version() == prior.Version {
					conflicts[file.Path] = prior.RunID
					issue = fmt.Sprintf("我和%s的修改重叠，已保留两个版本", prior.MemberName)
					if file.Type == "add" {
						issue = fmt.Sprintf("我和%s新建了同名文件，已保留两个版本", prior.MemberName)
					}
				}
			} else if result.Applied {
				versions[file.Path] = result.Result.Version()
				installed = append(installed, name)
				file = v.files.AppliedChange(file, before, result)
			} else {
				continue
			}
		}
		if issue != "" {
			file.Attribution = "conflict"
			issues = append(issues, name+" "+issue)
		}
		changes.Partial = changes.Partial || file.Partial
		changes.Files = append(changes.Files, file)
	}
	if len(changes.Files) > 0 {
		var applied, conflicted []domain.FileChange
		for _, file := range changes.Files {
			if file.Attribution == "conflict" {
				conflicted = append(conflicted, file)
			} else {
				applied = append(applied, file)
			}
		}
		job.artifacts.files(job, tx, v.files.Artifacts(applied, false), "native", "isolated")
		job.artifacts.files(job, tx, v.files.Artifacts(conflicted, true), "conflict", "conflict")
	}
	if len(versions) > 0 {
		if err := tx.InsertAudit(domain.AuditEvent{ID: newID(), Scope: t.Scope, ActorID: t.MemberID, Type: "project_versions_applied",
			EntityType: "turn", EntityID: t.ID, Payload: auditPayload(versions), CreatedAt: now()}); err != nil {
			return domain.RunChanges{}, err
		}
	}
	if len(conflicts) > 0 {
		if err := tx.InsertAudit(domain.AuditEvent{ID: newID(), Scope: t.Scope, ActorID: t.MemberID, Type: "project_version_conflicts",
			EntityType: "turn", EntityID: t.ID, Payload: auditPayload(conflicts), CreatedAt: now()}); err != nil {
			return domain.RunChanges{}, err
		}
	}
	if len(issues) > 0 {
		t.Reason = "部分文件存在冲突或未能核实，已保留恢复资料"
		t.Receipt.Reason = t.Reason
		t.Receipt.Text = "以下改动有冲突或需要核对，未写入项目。\n" + textExcerpt(strings.Join(issues, "\n"), 16384)
		if len(installed) > 0 {
			t.Receipt.Text += "\n已写入 " + textExcerpt(strings.Join(installed, "、"), 4096)
		}
		t.Receipt.Text += "\n工作台数据目录下的 parallel/" + string(t.ID) + " 保留了本轮文件，work 是我的版本，recovery 是基线和写入记录。"
		if t.ReplyMessageID != "" {
			t.Receipt.Text = "更正上一条消息中的写入结果。" + t.Receipt.Text
			correction, err := recordReply(tx, events, *t, job.subareaID, t.Receipt.Text, t.ReplyMessageID)
			if err != nil {
				return domain.RunChanges{}, err
			}
			t.ReplyMessageID = correction.ID
		}
	} else if t.ReplyMessageID != "" {
		t.Receipt.Text = ""
	} else if len(installed) > 0 && t.Receipt.Text == "" {
		t.Receipt.Text = "已写入 " + textExcerpt(strings.Join(installed, "、"), 4096)
	} else if len(edits.files) > 0 && len(installed) == 0 {
		t.Receipt.Text = "项目中已有相同结果，本轮没有重复写入。"
	}
	return changes, nil
}
