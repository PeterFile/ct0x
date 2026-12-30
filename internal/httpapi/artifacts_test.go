package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

type artifactAPI struct {
	domain.Service
	version domain.ArtifactVersion
}

func (a artifactAPI) ArtifactVersions(_ context.Context, scope domain.Scope, q domain.ArtifactQuery) (domain.Page[domain.ArtifactVersion], error) {
	if scope != a.version.Scope || q.ArtifactID != "artifact" || q.TaskID != "task" || q.MemberID != "owner" || q.RunID != "turn" || q.RepositoryID != "repo" || q.FileKey != "key" || q.Query != "目标" || q.Limit != 3 {
		return domain.Page[domain.ArtifactVersion]{}, domain.Invalid
	}
	return domain.Page[domain.ArtifactVersion]{Items: []domain.ArtifactVersion{a.version}}, nil
}

func (a artifactAPI) ArtifactVersion(_ context.Context, project, version domain.ID) (domain.ArtifactVersion, error) {
	if project != a.version.ProjectID || version != a.version.ID {
		return domain.ArtifactVersion{}, domain.NotFound
	}
	return a.version, nil
}

func (a artifactAPI) ArtifactContent(ctx context.Context, project, version domain.ID, resource string) (domain.ArtifactContent, error) {
	v, err := a.ArtifactVersion(ctx, project, version)
	if err != nil {
		return domain.ArtifactContent{}, err
	}
	name, data := v.Path, "0123456789"
	switch resource {
	case "":
	case "assets/clip.mp4":
		name, data = resource, "video"
	case "corrupt":
		return domain.ArtifactContent{Path: "index.html", Size: 10, WriteRange: func(io.Writer, int64, int64) error { return domain.Unavailable }}, nil
	default:
		return domain.ArtifactContent{}, domain.NotFound
	}
	return domain.ArtifactContent{Path: name, Size: int64(len(data)), WriteRange: func(w io.Writer, offset, length int64) error {
		_, err := io.WriteString(w, data[offset:offset+length])
		return err
	}}, nil
}

func TestArtifactREST(t *testing.T) {
	a := artifactAPI{version: domain.ArtifactVersion{ID: "v", Scope: domain.Scope{ProjectID: "p", ChannelID: "c"}, Path: "index.html", RootKey: "internal", Chunks: []domain.ArtifactChunk{{Hash: "private-chunk"}}}}
	s := serverFor(t, a, DefaultAddress)
	base := "/api/v1/projects/p/artifacts"
	list := base + "?channel_id=c&artifact_id=artifact&run_id=turn&task_id=task&member_id=owner&repository_id=repo&file_key=key&q=目标&limit=3"
	version := base + "/versions/v"
	content := version + "/content"
	for _, target := range []string{list, version, content} {
		res := callHTTP(t, s, http.MethodGet, target, "", nil)
		if res.Code != 200 || strings.Contains(res.Body.String(), "internal") || strings.Contains(res.Body.String(), "private-chunk") || res.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s: %d %s", target, res.Code, res.Body)
		}
		if target != content && !json.Valid(res.Body.Bytes()) {
			t.Fatal(res.Body)
		}
		for _, header := range []http.Header{{"Authorization": {"Bearer test"}}, {"Sec-Fetch-Site": {"cross-site"}}, {"Origin": {"null"}}} {
			if denied := callHTTP(t, s, http.MethodGet, target, "", header); denied.Code != 403 {
				t.Fatalf("unexpected access %s %d", target, denied.Code)
			}
		}
	}
	for target, want := range map[string]int{base + "?run_id=": 400, base + "?project_id=other": 400, content + "?resource=": 400, content + "?resource=../secret": 400, content + "?resource=%2Fsecret": 400, content + "?resource=private": 404, content + "?resource=corrupt": 503, version + "2": 404} {
		if got := callHTTP(t, s, http.MethodGet, target, "", nil); got.Code != want {
			t.Fatalf("%s: %d instead of %d: %s", target, got.Code, want, got.Body)
		}
	}
	for _, tc := range []struct {
		span               string
		code               int
		body, contentRange string
	}{
		{"", 200, "0123456789", ""}, {"bytes=2-4", 206, "234", "bytes 2-4/10"}, {"bytes=7-", 206, "789", "bytes 7-9/10"},
		{"bytes=-2", 206, "89", "bytes 8-9/10"}, {"bytes=8-90", 206, "89", "bytes 8-9/10"}, {"bytes=-90", 206, "0123456789", "bytes 0-9/10"},
		{"bytes=10-", 416, "", "bytes */10"}, {"bytes=5-2", 416, "", "bytes */10"}, {"bytes=-0", 416, "", "bytes */10"}, {"bytes=0-1,3-5", 416, "", "bytes */10"},
	} {
		header := http.Header{}
		if tc.span != "" {
			header.Set("Range", tc.span)
		}
		res := callHTTP(t, s, http.MethodGet, content, "", header)
		if res.Code != tc.code || res.Header().Get("Content-Range") != tc.contentRange || tc.code < 400 && res.Body.String() != tc.body {
			t.Fatalf("%q: %d %v %s", tc.span, res.Code, res.Header(), res.Body)
		}
		if tc.code < 400 && (!strings.HasPrefix(res.Header().Get("Content-Disposition"), "attachment") || res.Header().Get("Content-Type") != "application/octet-stream" ||
			res.Header().Get("X-Content-Type-Options") != "nosniff" || !strings.Contains(res.Header().Get("Content-Security-Policy"), "sandbox") || res.Header().Get("Cross-Origin-Resource-Policy") != "same-origin") {
			t.Fatal(res.Header())
		}
	}
	head := callHTTP(t, s, http.MethodHead, content+"?resource=assets%2Fclip.mp4", "", nil)
	if head.Code != 200 || head.Body.Len() != 0 || head.Header().Get("Content-Type") != "video/mp4" || head.Header().Get("Content-Length") != "5" || head.Header().Get("Accept-Ranges") != "bytes" {
		t.Fatalf("head %d %v %s", head.Code, head.Header(), head.Body)
	}
}
