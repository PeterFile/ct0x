package httpapi

import (
	"fmt"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"

	"agentworkspace/internal/domain"
)

const (
	artifactsPath       = projectPath + "/artifacts"
	artifactVersionPath = artifactsPath + "/versions/{version}"
	artifactContentPath = artifactVersionPath + "/content"
)

func listArtifacts(s domain.Service) Route {
	return localAccountRoute(read(artifactsPath, pageFields+" q channel_id task_id run_id member_id repository_id file_key artifact_id", func(q request) (domain.Page[domain.ArtifactVersion], error) {
		for _, field := range []string{"task_id", "run_id", "member_id", "repository_id", "file_key", "artifact_id"} {
			if q.query.Has(field) && (q.query.Get(field) == "" || !bounded(q.query.Get(field), 256)) {
				return domain.Page[domain.ArtifactVersion]{}, domain.Invalid
			}
		}
		return s.ArtifactVersions(q.ctx, q.scope, domain.ArtifactQuery{PageQuery: q.page, Query: q.query.Get("q"),
			ArtifactID: domain.ID(q.query.Get("artifact_id")), TaskID: domain.ID(q.query.Get("task_id")), RunID: domain.ID(q.query.Get("run_id")),
			MemberID: domain.ID(q.query.Get("member_id")), RepositoryID: domain.ID(q.query.Get("repository_id")), FileKey: q.query.Get("file_key")})
	}))
}

func artifactRange(value string, size int64) (int64, int64, bool) {
	span, ok := strings.CutPrefix(value, "bytes=")
	start, end, cut := strings.Cut(span, "-")
	if !ok || !cut || size == 0 {
		return 0, 0, false
	}
	if start == "" {
		count, err := strconv.ParseUint(end, 10, 63)
		if err != nil || count == 0 {
			return 0, 0, false
		}
		length := min(int64(count), size)
		return size - length, length, true
	}
	first, err := strconv.ParseUint(start, 10, 63)
	if err != nil || int64(first) >= size {
		return 0, 0, false
	}
	last := size - 1
	if end != "" {
		n, err := strconv.ParseUint(end, 10, 63)
		if err != nil || n < first {
			return 0, 0, false
		}
		last = min(int64(n), last)
	}
	return int64(first), last - int64(first) + 1, true
}

var artifactMediaTypes = map[string]string{
	".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".png": "image/png", ".gif": "image/gif", ".webp": "image/webp", ".avif": "image/avif",
	".mp3": "audio/mpeg", ".wav": "audio/wav", ".m4a": "audio/mp4", ".oga": "audio/ogg", ".ogg": "audio/ogg", ".flac": "audio/flac",
	".opus": "audio/ogg", ".aac": "audio/aac", ".m4v": "video/mp4",
	".mp4": "video/mp4", ".webm": "video/webm", ".ogv": "video/ogg", ".mov": "video/quicktime",
}

func downloadArtifact(s domain.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		q, err := readRequest(r, "resource")
		if err != nil {
			writeProblem(w, err)
			return
		}
		resource := q.query.Get("resource")
		if q.query.Has("resource") && (!fs.ValidPath(resource) || resource == "." || strings.Contains(resource, "\\")) {
			writeProblem(w, domain.Invalid)
			return
		}
		file, err := s.ArtifactContent(q.ctx, q.id("project"), q.id("version"), resource)
		if err != nil {
			writeProblem(w, err)
			return
		}
		out := artifactResponse{w: w, file: file, code: http.StatusOK, length: file.Size}
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
		w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'; frame-ancestors 'none'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if ranges := r.Header.Values("Range"); len(ranges) > 0 {
			var ok bool
			out.offset, out.length, ok = artifactRange(ranges[0], file.Size)
			if len(ranges) != 1 || !ok {
				w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", file.Size))
				WriteError(w, http.StatusRequestedRangeNotSatisfiable, "invalid", "请求的文件范围无效")
				return
			}
			out.code = http.StatusPartialContent
		}
		if r.Method != http.MethodHead {
			if err = file.WriteRange(&out, out.offset, out.length); err != nil {
				if out.started {
					panic(http.ErrAbortHandler)
				}
				writeProblem(w, err)
				return
			}
		}
		if !out.started {
			out.start()
		}
	}
}

type artifactResponse struct {
	w              http.ResponseWriter
	file           domain.ArtifactContent
	code           int
	offset, length int64
	started        bool
}

func (out *artifactResponse) start() {
	headers := out.w.Header()
	contentType := artifactMediaTypes[strings.ToLower(path.Ext(out.file.Path))]
	if contentType == "" {
		contentType = "application/octet-stream"
		headers.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": path.Base(out.file.Path)}))
	}
	headers.Set("Content-Type", contentType)
	headers.Set("Content-Length", strconv.FormatInt(out.length, 10))
	if out.code == http.StatusPartialContent {
		headers.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", out.offset, out.offset+out.length-1, out.file.Size))
	}
	out.w.WriteHeader(out.code)
	out.started = true
}

func (out *artifactResponse) Write(p []byte) (int, error) {
	if !out.started {
		out.start()
	}
	return out.w.Write(p)
}
