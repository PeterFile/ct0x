package httpapi

import (
	"context"
	"net/http"
	"testing"

	"agentworkspace/internal/domain"
)

type publicationAPI struct{ domain.Service }

func (publicationAPI) WorktreePublication(_ context.Context, project, attempt domain.ID, action domain.PublicationAction) (domain.PublicationView, error) {
	if project != "project" || attempt != "tree" || action != domain.PublicationPush {
		return domain.PublicationView{}, domain.Invalid
	}
	return domain.PublicationView{Preview: action, Confirmation: "bound"}, nil
}

func (publicationAPI) PublishWorktree(_ context.Context, project, attempt domain.ID, in domain.PublicationInput, m domain.Mutation) (domain.PublicationView, error) {
	if project != "project" || attempt != "tree" || in.Action != domain.PublicationPush || in.Confirmation != "bound" || m.Key != "post" || len(m.PayloadSHA256) != 64 {
		return domain.PublicationView{}, domain.Invalid
	}
	return domain.PublicationView{}, nil
}

func TestPublicationOnlyAcceptsLocalUserOperations(t *testing.T) {
	server := serverFor(t, publicationAPI{}, DefaultAddress)
	path := "/api/v1/projects/project/attempts/tree/worktree/publication"
	headers := http.Header{"Origin": {"http://" + server.Addr}, "Idempotency-Key": {"post"}}
	for _, tc := range []struct {
		method, suffix, body string
		header               http.Header
		want                 int
	}{
		{"GET", "?action=push", "", nil, 200},
		{"GET", "?action=push&repository=forged", "", nil, 400},
		{"GET", "?action=push", "", http.Header{"Authorization": {"Bearer member"}}, 403},
		{"GET", "?action=push", "", http.Header{"Sec-Fetch-Site": {"cross-site"}}, 403},
		{"POST", "", `{"action":"push","confirmation":"bound"}`, headers, 200},
		{"POST", "", `{"action":"push","confirmation":"bound","source":"prompt"}`, headers, 400},
		{"POST", "", `{"action":"push","confirmation":"bound","path":"/tmp"}`, headers, 400},
		{"POST", "", `{"action":"push","confirmation":"bound","url":"https://example.invalid"}`, headers, 400},
		{"POST", "", `{"action":"push","confirmation":"bound"}`, nil, 403},
		{"POST", "", `{"action":"push","confirmation":"bound"}`, http.Header{"Origin": {"http://" + server.Addr}, "Authorization": {"Bearer member"}}, 403},
		{"POST", "", `{"action":"push","confirmation":"bound"}`, http.Header{"Origin": {"https://example.invalid"}}, 403},
	} {
		res := callHTTP(t, server, tc.method, path+tc.suffix, tc.body, tc.header)
		if res.Code != tc.want || (tc.want == 200 && res.Header().Get("Cache-Control") != "no-store") {
			t.Errorf("%s %s %s: %d %s", tc.method, tc.suffix, tc.body, res.Code, res.Body)
		}
	}
}
