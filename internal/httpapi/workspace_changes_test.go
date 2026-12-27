package httpapi

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/coordination"
	"agentworkspace/internal/domain"
)

type workspaceChangesStub struct {
	domain.Service
	bus   *coordination.Events
	get   func(domain.ID) (domain.WorkspaceChanges, error)
	file  func(domain.ID, string, domain.ID) (domain.WorkspaceFileContent, error)
}

func (s workspaceChangesStub) Events() domain.EventBus { return s.bus }

func (s workspaceChangesStub) WorkspaceChanges(_ context.Context, projectID domain.ID) (domain.WorkspaceChanges, error) {
	if s.get != nil {
		return s.get(projectID)
	}
	if snap, ok := s.bus.WorkspaceChangesSnapshot(projectID); ok {
		return snap, nil
	}
	return domain.WorkspaceChanges{ProjectID: projectID, Files: []domain.WorkspaceFileChange{}}, nil
}

func (s workspaceChangesStub) WorkspaceFile(_ context.Context, projectID domain.ID, relPath string, runID domain.ID) (domain.WorkspaceFileContent, error) {
	return s.file(projectID, relPath, runID)
}

func TestWorkspaceChangesRESTAndValidation(t *testing.T) {
	bus := coordination.NewEvents()
	stub := workspaceChangesStub{
		bus: bus,
		get: func(projectID domain.ID) (domain.WorkspaceChanges, error) {
			if projectID == "missing" {
				return domain.WorkspaceChanges{}, domain.NotFound
			}
			return domain.WorkspaceChanges{ProjectID: projectID, Files: []domain.WorkspaceFileChange{}}, nil
		},
		file: func(projectID domain.ID, relPath string, runID domain.ID) (domain.WorkspaceFileContent, error) {
			if projectID == "missing" {
				return domain.WorkspaceFileContent{}, domain.NotFound
			}
			return domain.WorkspaceFileContent{Path: relPath, Content: "ok:" + string(runID), Patch: "+ok"}, nil
		},
	}
	server := serverFor(t, stub, DefaultAddress)

	res := callHTTP(t, server, http.MethodGet, "/api/v1/projects/p1/workspace-changes", "", nil)
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"files":[]`) {
		t.Fatalf("unexpected workspace-changes response: %d %s", res.Code, res.Body.String())
	}
	res = callHTTP(t, server, http.MethodGet, "/api/v1/projects/missing/workspace-changes", "", nil)
	if res.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", res.Code)
	}
	res = callHTTP(t, server, http.MethodGet, "/api/v1/projects/p1/workspace-changes?extra=1", "", nil)
	if res.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on extra query param, got %d", res.Code)
	}

	res = callHTTP(t, server, http.MethodGet, "/api/v1/projects/p1/workspace-changes/file?path=src/a.go&run_id=r1", "", nil)
	if res.Code != http.StatusOK {
		t.Fatalf("unexpected file status %d: %s", res.Code, res.Body.String())
	}
	var got domain.WorkspaceFileContent
	if err := json.Unmarshal(res.Body.Bytes(), &got); err != nil || got.Path != "src/a.go" || got.Content != "ok:r1" || got.Patch != "+ok" {
		t.Fatalf("unexpected file body: %+v %v", got, err)
	}

	for _, bad := range []string{
		"/api/v1/projects/p1/workspace-changes/file",
		"/api/v1/projects/p1/workspace-changes/file?path=",
		"/api/v1/projects/p1/workspace-changes/file?path=a.go&run_id=",
		"/api/v1/projects/p1/workspace-changes/file?path=a.go&run_id=" + strings.Repeat("x", 257),
		"/api/v1/projects/p1/workspace-changes/file?path=a.go&unknown=1",
		"/api/v1/projects/p1/changes/r1/file?key=" + strings.Repeat("a", 64) + "&content=",
		"/api/v1/projects/p1/changes/r1/file?key=" + strings.Repeat("a", 64) + "&content=2",
		"/api/v1/projects/p1/changes/r1/file?key=" + strings.Repeat("a", 64) + "&content=1&tree_id=other",
		"/api/v1/projects/p1/changes/r1/file?key=" + strings.Repeat("a", 64) + "&content=1&path=a.go",
	} {
		r := callHTTP(t, server, http.MethodGet, bad, "", nil)
		if r.Code != http.StatusBadRequest {
			t.Errorf("%s: got %d, want 400", bad, r.Code)
		}
	}
}

func TestWorkspaceChangesSSEStreamAndIdleExpiry(t *testing.T) {
	bus := coordination.NewEvents()
	stub := workspaceChangesStub{
		bus: bus,
		get: func(projectID domain.ID) (domain.WorkspaceChanges, error) {
			if projectID == "missing" {
				return domain.WorkspaceChanges{}, domain.NotFound
			}
			if snap, ok := bus.WorkspaceChangesSnapshot(projectID); ok {
				return snap, nil
			}
			return domain.WorkspaceChanges{ProjectID: projectID, Files: []domain.WorkspaceFileChange{}}, nil
		},
	}

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := serverFor(t, stub, listener.Addr().String())
	go server.Serve(listener)
	t.Cleanup(func() { _ = server.Close() })

	client := &http.Client{Timeout: 4 * time.Second}
	notFoundRes, err := client.Get("http://" + server.Addr + "/api/v1/projects/missing/workspace-changes/stream")
	if err != nil {
		t.Fatal(err)
	}
	_ = notFoundRes.Body.Close()
	if notFoundRes.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for missing project stream, got %d", notFoundRes.StatusCode)
	}

	res, err := client.Get("http://" + server.Addr + "/api/v1/projects/p1/workspace-changes/stream")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("unexpected stream headers: %d %s", res.StatusCode, res.Header.Get("Content-Type"))
	}

	scanner := bufio.NewScanner(res.Body)
	readChanges := func() domain.WorkspaceChanges {
		t.Helper()
		frame := readLiveSSEFrame(t, scanner)
		if frame.kind != "workspace_changes" {
			t.Fatalf("unexpected event kind %q", frame.kind)
		}
		var out domain.WorkspaceChanges
		if err := json.Unmarshal([]byte(frame.data), &out); err != nil {
			t.Fatalf("decode workspace_changes: %v", err)
		}
		return out
	}

	first := readChanges()
	if first.ProjectID != "p1" || first.Live || len(first.Files) != 0 {
		t.Fatalf("bad initial SSE frame: %+v", first)
	}

	bus.StartWorkspaceChanges("p1", "t1", "m1", "编码", false, "", nil)
	bus.UpdateWorkspaceChanges("p1", "t1", []domain.WorkspaceFileChange{
		{Key: "k1", Path: "main.go", Action: domain.LiveChangeCreated, Additions: 3},
	}, "", false)
	live := readChanges()
	if !live.Live || len(live.Files) != 1 || live.Files[0].Path != "main.go" || live.Files[0].Action != domain.LiveChangeCreating {
		t.Fatalf("bad debounced live SSE frame: %+v", live)
	}

	bus.FinishWorkspaceChanges("p1", "t1", false, "", []domain.WorkspaceFileChange{
		{Key: "k1", Path: "main.go", Action: domain.LiveChangeCreated, Additions: 3},
	}, false)
	done := readChanges()
	if done.Live || len(done.Files) != 1 || done.Files[0].Action != domain.LiveChangeCreated {
		t.Fatalf("bad finished SSE frame: %+v", done)
	}

	mux := http.NewServeMux()
	mux.Handle("GET "+workspaceChangesStreamPath, workspaceChangesStream(stub))
	expiry := make(chan error, 1)
	idleServer := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 300*time.Millisecond)
		defer cancel()
		mux.ServeHTTP(shortSSEWriteDeadline{w}, r.WithContext(ctx))
		expiry <- ctx.Err()
	}))
	idleServer.Config.WriteTimeout = restWriteTimeout
	idleServer.Start()
	defer idleServer.Close()

	idleClient := idleServer.Client()
	idleClient.Timeout = 2 * time.Second
	idleRes, err := idleClient.Get(idleServer.URL + "/api/v1/projects/p1/workspace-changes/stream")
	if err != nil {
		t.Fatal(err)
	}
	defer idleRes.Body.Close()
	body, err := io.ReadAll(idleRes.Body)
	if err != nil || !strings.HasPrefix(string(body), "event: workspace_changes\ndata: ") {
		t.Fatalf("idle stream failed: body=%q err=%v", body, err)
	}
	if err := <-expiry; err != context.DeadlineExceeded {
		t.Fatalf("stream ended before expiry: %v", err)
	}
}
