package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

type routeDeadlineService struct {
	domain.Service
	onRequest func(context.Context)
}

func (s routeDeadlineService) SendMessage(ctx context.Context, scope domain.Scope, _ domain.MessageInput, _ domain.Mutation) (domain.MessageResult, error) {
	s.onRequest(ctx)
	return domain.MessageResult{Message: domain.Message{ID: "saved", Scope: scope}}, nil
}
func (s routeDeadlineService) CreateProject(ctx context.Context, _ domain.ProjectInput, _ domain.Mutation) (domain.Project, error) {
	s.onRequest(ctx)
	return domain.Project{ID: "saved"}, nil
}

func (s routeDeadlineService) InspectProject(ctx context.Context, _ domain.ID, _ domain.Mutation) (domain.Inspection, error) {
	s.onRequest(ctx)
	return domain.Inspection{}, nil
}

func (s routeDeadlineService) DeleteScope(ctx context.Context, scope domain.Scope, _ domain.ScopeDeleteInput, _ domain.Mutation) (domain.ScopeDeleteReceipt, error) {
	s.onRequest(ctx)
	return domain.ScopeDeleteReceipt{Scope: scope, AuditID: "deleted"}, nil
}

func (s routeDeadlineService) AuthenticateMember(context.Context, string) (domain.ExecutionIdentity, error) {
	return domain.ExecutionIdentity{}, nil
}

func (s routeDeadlineService) CallMemberTool(ctx context.Context, _ domain.ExecutionIdentity, _ domain.MemberCall) (any, error) {
	s.onRequest(ctx)
	return nil, domain.Conflict
}

type routeDeadlineWriter struct {
	*httptest.ResponseRecorder
	deadline time.Time
}

func (w *routeDeadlineWriter) SetWriteDeadline(d time.Time) error {
	w.deadline = d
	return nil
}

func TestMessageMutationHasDedicatedRequestAndWriteDeadline(t *testing.T) {
	for _, tc := range []struct {
		path   string
		body   string
		want   time.Duration
		status int
	}{
		{"/api/v1/projects/example/channels/example/messages", `{"content":"fixture"}`, messageRequestTimeout, http.StatusCreated},
		{"/api/v1/projects", `{"name":"fixture"}`, restRequestTimeout, http.StatusCreated},
		{inspectionGrantsPath + "/grant/inspect", `{}`, 90 * time.Second, http.StatusOK},
	} {
		t.Run(tc.path, func(t *testing.T) {
			var observed time.Time
			app := routeDeadlineService{onRequest: func(ctx context.Context) {
				var ok bool
				observed, ok = ctx.Deadline()
				if !ok {
					t.Fatal("mutation context has no deadline")
				}
			}}
			server := serverFor(t, app, DefaultAddress)
			request := httptest.NewRequest(http.MethodPost, "http://"+DefaultAddress+tc.path, strings.NewReader(tc.body))
			request.Header.Set("Content-Type", "application/json")
			request.Header.Set("Idempotency-Key", "test-deadline")
			response := &routeDeadlineWriter{ResponseRecorder: httptest.NewRecorder()}
			start := time.Now()
			server.Handler.ServeHTTP(response, request)
			used := observed.Sub(start)
			if response.Code != tc.status || used < tc.want-2*time.Second || used > tc.want+2*time.Second {
				t.Fatalf("status %d with deadline %s, want %s", response.Code, used, tc.want)
			}
			if tc.want > restRequestTimeout {
				if response.deadline.Sub(observed) != restWriteTimeout-restRequestTimeout {
					t.Fatalf("response deadline %s differed from request deadline %s", response.deadline, observed)
				}
			} else if !response.deadline.IsZero() {
				t.Fatalf("ordinary route received extended deadline %s", response.deadline)
			}
		})
	}
}

func TestDeleteScopeHasDedicatedRequestAndWriteDeadline(t *testing.T) {
	for _, path := range []string{"/api/v1/projects/example", "/api/v1/projects/example/channels/example"} {
		t.Run(path, func(t *testing.T) {
			var observed time.Time
			app := routeDeadlineService{onRequest: func(ctx context.Context) {
				var ok bool
				observed, ok = ctx.Deadline()
				if !ok {
					t.Fatal("delete context has no deadline")
				}
			}}
			server := serverFor(t, app, DefaultAddress)
			request := httptest.NewRequest(http.MethodDelete, "http://"+DefaultAddress+path, strings.NewReader(`{"confirm_name":"fixture"}`))
			request.Header.Set("Content-Type", "application/json")
			request.Header.Set("Idempotency-Key", "delete-deadline")
			response := &routeDeadlineWriter{ResponseRecorder: httptest.NewRecorder()}
			start := time.Now()
			server.Handler.ServeHTTP(response, request)
			used := observed.Sub(start)
			if response.Code != http.StatusOK || used < longMutationTimeout-2*time.Second || used > longMutationTimeout+2*time.Second {
				t.Fatalf("status %d with deadline %s, want %s", response.Code, used, longMutationTimeout)
			}
			if response.deadline.Sub(observed) != restWriteTimeout-restRequestTimeout {
				t.Fatalf("response deadline %s differed from request deadline %s", response.deadline, observed)
			}
		})
	}
}

func TestMemberMCPMutationReceivesLongerRequestAndWriteDeadline(t *testing.T) {
	var observed time.Time
	app := routeDeadlineService{onRequest: func(ctx context.Context) {
		observed, _ = ctx.Deadline()
	}}
	server := serverFor(t, app, DefaultAddress)
	request := httptest.NewRequest(http.MethodPost, "http://"+DefaultAddress+domain.MemberMCPPath, strings.NewReader(
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"send_message","arguments":{"idempotency_key":"fixture","content":"确认"}}}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json, text/event-stream")
	request.Header.Set("Authorization", "Bearer bound-member")
	response := &routeDeadlineWriter{ResponseRecorder: httptest.NewRecorder()}
	start := time.Now()
	server.Handler.ServeHTTP(response, request)
	used := observed.Sub(start)
	if response.Code != http.StatusOK || used < longMutationTimeout-2*time.Second || used > longMutationTimeout+2*time.Second {
		t.Fatalf("member mutation status %d with deadline %s, want %s", response.Code, used, longMutationTimeout)
	}
	if response.deadline.Sub(observed) != restWriteTimeout-restRequestTimeout {
		t.Fatalf("response deadline %s differed from request deadline %s", response.deadline, observed)
	}
}
