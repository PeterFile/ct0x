package httpapi

import (
	"encoding/hex"
	"net/http"
	"strconv"
	"strings"

	"agentworkspace/internal/domain"
)

const (
	worktreePatchPath        = attemptPath + "/worktree/patch"
	worktreeThreeWayPath     = attemptPath + "/worktree/three-way"
	worktreeThreeWayDiffPath = worktreeThreeWayPath + "/diff"
)

func worktreeStart(value string) (int, error) {
	if value == "" {
		return 0, nil
	}
	index, err := strconv.Atoi(value)
	if err != nil || index < 0 {
		return 0, domain.Invalid
	}
	return index, nil
}

func worktreeDigest(value string) bool {
	if len(value) != 64 {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func worktreeDiffCursor(value string) (int64, string, error) {
	if value == "" {
		return 0, "", nil
	}
	start, digest, found := strings.Cut(value, ":")
	offset, err := strconv.ParseInt(start, 10, 64)
	if !found || err != nil || offset <= 0 || !worktreeDigest(digest) {
		return 0, "", domain.Invalid
	}
	return offset, digest, nil
}

func downloadWorktreePatch(s domain.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		q, err := readRequest(r, "revision")
		if err != nil {
			writeProblem(w, err)
			return
		}
		revision := q.query.Get("revision")
		if !worktreeDigest(revision) {
			writeProblem(w, domain.Invalid)
			return
		}
		out := worktreePatchResponse{response: w}
		if err := s.WriteWorktreePatch(q.ctx, q.id("project"), q.id("attempt"), revision, &out); err != nil {
			if out.started {
				panic(http.ErrAbortHandler)
			}
			writeProblem(w, err)
			return
		}
		if !out.started {
			_, _ = out.Write(nil)
		}
	}
}

type worktreePatchResponse struct {
	response http.ResponseWriter
	started  bool
}

func (w *worktreePatchResponse) Write(data []byte) (int, error) {
	if !w.started {
		headers := w.response.Header()
		headers.Set("Content-Type", "application/octet-stream")
		headers.Set("Content-Disposition", "attachment; filename=worktree.patch")
		headers.Set("X-Content-Type-Options", "nosniff")
		headers.Set("Cache-Control", "no-store")
		w.started = true
	}
	return w.response.Write(data)
}
