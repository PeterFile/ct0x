package platform

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"unicode/utf8"

	"agentworkspace/internal/domain"
)

var invalidPrerequisiteFile = domain.Problem{Code: domain.PreconditionFailed, Message: "依赖的交回文件已变更或无法读取，请重新交回可用产物"}

func taskOutputFile(dir, slot, name string) (domain.TaskArtifactFile, error) {
	var file domain.TaskArtifactFile
	if !fs.ValidPath(name) || !safeArtifactSegment(slot) {
		return file, invalidPrerequisiteFile
	}
	for part := range strings.SplitSeq(name, "/") {
		if !safeArtifactSegment(part) || strings.HasPrefix(part, ".") {
			return file, invalidPrerequisiteFile
		}
	}
	path := filepath.Join(dir, slot, name)
	canonical, err := filepath.EvalSymlinks(path)
	if err != nil || canonical != path {
		return file, invalidPrerequisiteFile
	}
	root, err := os.OpenRoot(filepath.Join(dir, slot))
	if err != nil {
		return file, invalidPrerequisiteFile
	}
	defer root.Close()
	handle, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return file, invalidPrerequisiteFile
	}
	defer handle.Close()
	before, err := handle.Stat()
	if err != nil || !before.Mode().IsRegular() || before.Sys().(*syscall.Stat_t).Nlink != 1 {
		return file, invalidPrerequisiteFile
	}
	digest := sha256.New()
	n, err := io.Copy(digest, io.LimitReader(handle, before.Size()+1))
	if err != nil || n != before.Size() {
		return file, invalidPrerequisiteFile
	}
	after, err := root.Lstat(name)
	if err != nil || !os.SameFile(before, after) || !before.ModTime().Equal(after.ModTime()) || after.Size() != n || after.Sys().(*syscall.Stat_t).Nlink != 1 {
		return file, invalidPrerequisiteFile
	}
	return domain.TaskArtifactFile{Path: slot + "/" + name, SizeBytes: n, SHA256: hex.EncodeToString(digest.Sum(nil))}, nil
}

func referencedOutput(dir, slot, before, after string) (domain.TaskArtifactFile, error) {
	quote, _ := utf8.DecodeLastRuneInString(before)
	end := map[rune]string{'`': "`", '"': "\"", '\'': "'", '“': "”", '‘': "’", '「': "」"}[quote]
	if end != "" {
		name, _, ok := strings.Cut(after, end)
		if !ok {
			return domain.TaskArtifactFile{}, invalidPrerequisiteFile
		}
		return taskOutputFile(dir, slot, name)
	}
	name := after
	if i := strings.IndexAny(name, "\r\n\t，。；：！？、（）【】<>[](),;!?\"'`"); i >= 0 {
		name = name[:i]
	}
	name = strings.TrimRight(name, " .:")
	file, err := taskOutputFile(dir, slot, name)
	if err != nil {
		if first, _, ok := strings.Cut(name, " "); ok {
			return taskOutputFile(dir, slot, first)
		}
	}
	return file, err
}

func recordTaskOutput(tx domain.Transaction, dir string, report domain.WorkReport) error {
	proof := domain.WorkOutput{ReadyForDependents: report.ReadyForDependents}
	slot := taskArtifactSlot(report.AssignmentID, report.DelegationID)
	remaining := report.Report
	for {
		before, after, ok := strings.Cut(remaining, slot+"/")
		if !ok {
			break
		}
		match, err := referencedOutput(dir, slot, before, after)
		if err != nil {
			return domain.Problem{Code: domain.Invalid, Message: "参数 report 引用的任务产物无效，请写完文件并核对相对于 task_artifacts.read_dir 的完整路径。含空格或标点时请用反引号包裹路径"}
		}
		remaining = after[len(match.Path)-len(slot)-1:]
		if !slices.Contains(proof.Artifacts, match) {
			proof.Artifacts = append(proof.Artifacts, match)
		}
	}
	if !proof.ReadyForDependents && len(proof.Artifacts) == 0 {
		return nil
	}
	return tx.InsertAudit(domain.AuditEvent{ID: newID(), Scope: report.Scope, ActorID: report.AuthorID, Type: "output", EntityType: "work_report", EntityID: report.ID, Payload: auditPayload(proof), CreatedAt: report.CreatedAt})
}

func (s *Service) verifyPrerequisiteFiles(r domain.Reader, d domain.WorkDelegation) error {
	for _, id := range d.PrerequisiteReportIDs {
		report, err := r.WorkReport(d.Scope, d.TaskID, id)
		if err != nil {
			return err
		}
		if report.AssignmentID != d.AssignmentID || report.TaskRevision != d.TaskRevision || report.MandateID != d.MandateID || report.AuthorityGeneration != d.AuthorityGeneration {
			return invalidPrerequisiteFile
		}
		if len(report.Artifacts) == 0 {
			continue
		}
		dir, err := taskArtifactReadDir(s.cfg.DataDir, d.ProjectID, d.TaskID)
		if err != nil {
			return err
		}
		slot := taskArtifactSlot(report.AssignmentID, report.DelegationID)
		for _, file := range report.Artifacts {
			name, ok := strings.CutPrefix(file.Path, slot+"/")
			if !ok {
				return invalidPrerequisiteFile
			}
			current, err := taskOutputFile(dir, slot, name)
			if err != nil || current != file {
				return invalidPrerequisiteFile
			}
		}
	}
	return nil
}
