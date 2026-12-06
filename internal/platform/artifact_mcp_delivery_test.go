package platform_test

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"agentworkspace/internal/domain"
)

func TestVerificationRequestPagesPinnedArtifactVersions(t *testing.T) {
	f := collaborationSetup(t, false)
	owner := f.next(t)
	defer close(owner.release)

	publish := func(name, content string, prior domain.ArtifactRef) domain.ArtifactVersion {
		t.Helper()
		version, err := f.s.PublishArtifact(f.ctx, f.scope, domain.PublishInput{
			Name: name, SourceTaskID: f.task.ID, Content: &content,
			ArtifactID: prior.ArtifactID, ExpectedVersionID: prior.VersionID,
		}, key(name))
		if err != nil || !version.Applied {
			t.Fatalf("publish fixture %q: %+v %v", name, version, err)
		}
		return version
	}
	const step = domain.MaxWorkspaceReadChunkBytes
	oldText := strings.Repeat("a", step-1) + "🧪" + strings.Repeat("审阅", 190000)
	binary := strings.Repeat("\x00\xff\x5a\x80\x12", 251111)
	escaped := strings.Repeat("<", domain.MaxMCPToolPayloadBytes/6+1)
	text := publish("large text", oldText, domain.ArtifactRef{})
	blob := publish("large binary", binary, domain.ArtifactRef{})
	html := publish("escaped text", escaped, domain.ArtifactRef{})
	submission := f.submitForVerification(t, owner, []domain.ArtifactRef{artifactRef(text), artifactRef(blob), artifactRef(html)})
	updated := publish("new unpinned version", "替换后的当前版本", artifactRef(text))
	request := response[domain.Verification](t, f.requestVerifier(submission, f.child.ID), http.StatusCreated)
	replay := response[domain.Verification](t, f.requestVerifier(submission, f.child.ID), http.StatusCreated)
	if request.ID == "" || replay.ID != request.ID || request.Outcome != domain.VerificationPending {
		t.Fatalf("admission replay changed the request: %+v / %+v", request, replay)
	}
	run := f.next(t)
	defer close(run.release)
	id, err := f.s.AuthenticateVerifier(f.ctx, run.request.MCPToken)
	if err != nil {
		t.Fatal(err)
	}
	arguments := func(version domain.ArtifactVersion, offset *int64, revision string) string {
		t.Helper()
		payload, err := json.Marshal(domain.ToolVerifierReadArtifactInput{ArtifactRef: artifactRef(version), Offset: offset, Revision: revision})
		if err != nil {
			t.Fatal(err)
		}
		return string(payload)
	}
	tool := func(name, args string) *httptest.ResponseRecorder {
		return f.tool(run, verifierMCP, name, args)
	}
	requireProblem := func(name, args string, code domain.Code) {
		t.Helper()
		result := response[libraryRPCResult](t, tool(name, args), http.StatusOK)
		if problem := libraryToolPayload[domain.Problem](t, result, true); problem.Code != code {
			t.Fatalf("%s returned %s, want %s", name, problem.Code, code)
		}
	}
	const read = "read_artifact"
	const verdict = "record_verification"
	verdictArgs := func(id string) string {
		return fmt.Sprintf(`{"idempotency_key":%q,"outcome":"passed","evidence":"比对已交付的全部原始字节"}`, id)
	}
	runPath := "/api/v1/me/agent-runs/" + string(id.TurnID)
	timeline := func() []domain.ArtifactRead {
		return response[domain.AgentRun](t, f.request("GET", runPath, "", "", ""), http.StatusOK).ArtifactReads
	}
	requireProblem(read, arguments(updated, nil, ""), domain.Forbidden)
	requireProblem(read, arguments(text, nil, blob.BlobHash), domain.Conflict)
	for _, invalid := range []string{
		strings.TrimSuffix(arguments(text, nil, ""), "}") + `,"read_grant_id":"foreign"}`,
		strings.TrimSuffix(arguments(text, nil, ""), "}") + `,"path":"source.txt"}`,
		arguments(blob, new(blob.Size+1), blob.BlobHash),
		arguments(blob, new(int64(1)), ""),
	} {
		if got := response[libraryRPCResult](t, tool(read, invalid), http.StatusOK); got.Error.Code != -32602 {
			t.Fatalf("invalid verifier read inputs exposed a result: %+v", got)
		}
	}
	if got := f.tool(owner, verifierMCP, read, arguments(text, nil, "")); got.Code != http.StatusUnauthorized {
		t.Fatalf("owner token reached verifier artifact pages: %d", got.Code)
	}

	readPage := func(version domain.ArtifactVersion, offset *int64, encoding string) (domain.ToolReadArtifactResult, []byte) {
		t.Helper()
		revision := ""
		if offset != nil {
			revision = version.BlobHash
		}
		page := toolResponse[domain.ToolReadArtifactResult](t, tool(read, arguments(version, offset, revision)))
		wantOffset := int64(0)
		if offset != nil {
			wantOffset = *offset
		}
		if page.ArtifactContent == nil || artifactRef(page.Version) != artifactRef(version) || page.Version.Size != version.Size ||
			page.Version.BlobHash != version.BlobHash || page.Offset == nil || *page.Offset != wantOffset ||
			page.Revision != version.BlobHash || page.Encoding != encoding {
			t.Fatalf("page did not identify the pinned artifact, offset and encoding: %+v", page)
		}
		raw := []byte(page.Content)
		if encoding == "base64" {
			var err error
			raw, err = base64.StdEncoding.DecodeString(page.Content)
			if err != nil {
				t.Fatal(err)
			}
		} else if !utf8.Valid(raw) {
			t.Fatal("text page split a UTF-8 character")
		}
		if len(raw) == 0 || len(raw) > step || page.ChunkSHA256 != key(string(raw)).PayloadSHA256 {
			t.Fatalf("invalid page length or SHA-256: %d %q", len(raw), page.ChunkSHA256)
		}
		end := wantOffset + int64(len(raw))
		if (end != version.Size && (page.NextOffset == nil || *page.NextOffset != end)) || (end == version.Size && page.NextOffset != nil) {
			t.Fatalf("incorrect continuation at %d, next=%v", end, page.NextOffset)
		}
		return page, raw
	}
	tail := blob.Size - 4
	_, last := readPage(blob, &tail, "base64")
	if string(last) != binary[tail:] || len(timeline()) != 0 {
		t.Fatal("tail page fabricated a complete read")
	}
	requireProblem(verdict, verdictArgs("tail-alone"), domain.PreconditionFailed)

	var reconstructed strings.Builder
	for _, item := range []struct {
		version domain.ArtifactVersion
		content string
	}{
		{text, oldText}, {html, escaped},
	} {
		reconstructed.Reset()
		var offset *int64
		for {
			page, raw := readPage(item.version, offset, "utf-8")
			if item.version.ID == text.ID && offset == nil && len(raw) != step-1 {
				t.Fatalf("initial UTF-8 page returned %d bytes, want %d", len(raw), step-1)
			}
			reconstructed.Write(raw)
			offset = page.NextOffset
			if offset == nil {
				break
			}
		}
		if reconstructed.String() != item.content || key(reconstructed.String()).PayloadSHA256 != item.version.BlobHash {
			t.Fatal("text pages changed the pinned bytes")
		}
	}

	missing := int64(step)
	failedWriter := &failingMCPResponseWriter{flushErr: errors.New("connection reset")}
	failBody := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"read_artifact","arguments":%s}}`, arguments(blob, &missing, blob.BlobHash))
	failedRequest := httptest.NewRequest(http.MethodPost, "http://"+f.server.Addr+verifierMCP, strings.NewReader(failBody))
	failedRequest.Header.Set("Content-Type", "application/json")
	failedRequest.Header.Set("Accept", "application/json, text/event-stream")
	failedRequest.Header.Set("Authorization", "Bearer "+run.request.MCPToken)
	f.server.Handler.ServeHTTP(failedWriter, failedRequest)
	if failedWriter.status != http.StatusOK {
		t.Fatalf("setup did not fail a successful chunk response flush: %d", failedWriter.status)
	}

	gotBinary := make([]byte, len(binary))
	first, raw := readPage(blob, nil, "base64")
	copy(gotBinary, raw)
	if first.NextOffset == nil || *first.NextOffset != missing {
		t.Fatal("unexpected binary page length")
	}
	for offset := new(int64(2 * step)); offset != nil; {
		page, raw := readPage(blob, offset, "base64")
		copy(gotBinary[*offset:], raw)
		offset = page.NextOffset
	}
	requireProblem(verdict, verdictArgs("page-gap"), domain.PreconditionFailed)
	if len(timeline()) != 2 {
		t.Fatal("a failed binary response closed the missing range")
	}
	_, raw = readPage(blob, &missing, "base64")
	copy(gotBinary[missing:], raw)
	readPage(blob, &missing, "base64")
	if string(gotBinary) != binary || key(string(gotBinary)).PayloadSHA256 != blob.BlobHash || len(timeline()) != 3 {
		t.Fatal("out-of-order delivery or duplicate receipts changed the pinned result")
	}

	passed := toolResponse[domain.Verification](t, tool(verdict, verdictArgs("passed")))
	if passed.Outcome != domain.VerificationPassed || passed.SubmissionID != submission.ID {
		t.Fatalf("fully delivered artifacts did not authorize the verdict: %+v", passed)
	}
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		turn, err := r.Turn(id.TurnID)
		if err != nil {
			return err
		}
		sequence, err := r.SubmissionArtifactReadSequence(turn, submission.ID)
		if err != nil {
			return err
		}
		results, err := r.Verifications(id.Scope, f.task.ID, domain.PageQuery{})
		if err != nil {
			return err
		}
		for _, item := range results.Items {
			if item.ID == passed.ID && item.ArtifactReadSequence > 0 && item.ArtifactReadSequence == sequence {
				return nil
			}
		}
		return errors.New("stored verdict lacks the complete SQLite artifact read sequence")
	}); err != nil {
		t.Fatal(err)
	}
	accept := fmt.Sprintf(`{"submission_id":%q,"outcome":"accepted"}`, submission.ID)
	response[domain.Review](t, f.request("POST", f.path()+"/reviews", accept, "accept-reviewed-pages", ""), http.StatusCreated)
	run.outcome <- domain.RunSucceeded
	waitFor(t, func() bool {
		finished, err := f.s.AgentRun(f.ctx, id.TurnID)
		return err == nil && finished.State == domain.RunSucceeded
	})
	if closed := tool(read, arguments(blob, &missing, blob.BlobHash)); closed.Code != http.StatusUnauthorized {
		t.Fatalf("closed verifier session still accepted a continuation: %d", closed.Code)
	}
}

func artifactRef(version domain.ArtifactVersion) domain.ArtifactRef {
	return domain.ArtifactRef{ArtifactID: version.ArtifactID, VersionID: version.ID}
}

func TestMCPArtifactReadTimelineRequiresDelivery(t *testing.T) {
	for _, role := range []string{"member", "verifier"} {
		t.Run(role, func(t *testing.T) {
			f := collaborationSetup(t, false)
			owner := f.next(t)
			defer close(owner.release)

			publish := func(body, key string) domain.ArtifactRef {
				t.Helper()
				payload := fmt.Sprintf(`{"name":"交付样本","task_id":%q,"content":%q}`, f.task.ID, body)
				version := response[domain.ArtifactVersion](t, f.request("POST", channelAPI(f.scope)+"/artifacts", payload, key, ""), http.StatusCreated)
				return domain.ArtifactRef{ArtifactID: version.ArtifactID, VersionID: version.ID}
			}
			const smallBody = "可以完整交付的样本正文"
			small := publish(smallBody, "small-sample")

			endpoint, run, identity := domain.MemberMCPPath, owner, owner.identity
			call := f.s.CallMemberTool
			directRef, directBody := small, smallBody
			var directInput any = small
			if role == "verifier" {
				submission := f.submitForVerification(t, owner, []domain.ArtifactRef{small})
				response[domain.Verification](t, f.requestVerifier(submission, f.child.ID), http.StatusCreated)
				run = f.next(t)
				defer close(run.release)
				var err error
				identity, err = f.s.AuthenticateVerifier(f.ctx, run.request.MCPToken)
				if err != nil {
					t.Fatal(err)
				}
				endpoint, call = verifierMCP, f.s.CallVerifierTool
				directInput = domain.ToolVerifierReadArtifactInput{ArtifactRef: directRef}
			} else {
				directBody = strings.Repeat("<", domain.MaxMCPToolPayloadBytes/6+1)
				directRef = publish(directBody, "large-sample")
				directInput = domain.ToolReadArtifactInput{ArtifactRef: directRef}
			}
			read := func(w http.ResponseWriter, ref domain.ArtifactRef) {
				body := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"read_artifact","arguments":{"artifact_id":%q,"version_id":%q}}}`,
					ref.ArtifactID, ref.VersionID)
				r := httptest.NewRequest(http.MethodPost, "http://"+f.server.Addr+endpoint, strings.NewReader(body))
				r.Header.Set("Content-Type", "application/json")
				r.Header.Set("Accept", "application/json, text/event-stream")
				r.Header.Set("Authorization", "Bearer "+run.request.MCPToken)
				f.server.Handler.ServeHTTP(w, r)
			}
			timeline := func(t *testing.T) []domain.ArtifactRead {
				t.Helper()
				path := "/api/v1/me/agent-runs/" + string(identity.TurnID)
				got := response[domain.AgentRun](t, f.request("GET", path, "", "", ""), http.StatusOK)
				if got.ID != identity.TurnID || got.Scope != identity.Scope || got.MemberID != identity.MemberID {
					t.Fatalf("timeline has the wrong turn, scope or actor: %+v", got.Turn)
				}
				return got.ArtifactReads
			}
			checkRead := func(t *testing.T, value domain.ToolReadArtifactResult, ref domain.ArtifactRef, body string) {
				t.Helper()
				if value.ArtifactContent == nil || value.Version.ArtifactID != ref.ArtifactID || value.Version.ID != ref.VersionID || value.Content != body {
					t.Fatalf("read did not return the complete artifact version %v", ref)
				}
			}
			checkReceipt := func(t *testing.T, before []domain.ArtifactRead, ref domain.ArtifactRef) {
				t.Helper()
				got := timeline(t)
				if len(got) != len(before)+1 || got[0].ArtifactRef != ref || got[0].ID == "" ||
					got[0].CreatedAt.IsZero() || !slices.Equal(got[1:], before) {
					t.Fatalf("timeline does not contain exactly one new receipt for %v: %+v", ref, got)
				}
			}

			t.Run("delivered", func(t *testing.T) {
				before := timeline(t)
				w := httptest.NewRecorder()
				read(w, small)
				checkRead(t, toolResponse[domain.ToolReadArtifactResult](t, w), small, smallBody)
				checkReceipt(t, before, small)
			})
			if role == "member" {
				t.Run("over_limit", func(t *testing.T) {
					before := timeline(t)
					w := httptest.NewRecorder()
					read(w, directRef)
					got := response[struct {
						Error  struct{ Code int }
						Result json.RawMessage
					}](t, w, http.StatusOK)
					if got.Error.Code != -32603 || len(got.Result) != 0 {
						t.Fatalf("oversized response = %d %s, want JSON-RPC error -32603 without a result", w.Code, w.Body.String())
					}
					if after := timeline(t); !slices.Equal(after, before) {
						t.Errorf("oversized response changed artifact reads from %d to %d", len(before), len(after))
					}
				})
			}
			for _, failure := range []struct {
				name   string
				writer failingMCPResponseWriter
			}{
				{"write_error", failingMCPResponseWriter{writeErr: errors.New("broken pipe")}},
				{"short_write", failingMCPResponseWriter{shortWrite: true}},
				{"flush_error", failingMCPResponseWriter{flushErr: errors.New("connection reset")}},
			} {
				t.Run(failure.name, func(t *testing.T) {
					before := timeline(t)
					read(&failure.writer, small)
					if failure.writer.status != http.StatusOK {
						t.Fatalf("response writer received status %d, want %d", failure.writer.status, http.StatusOK)
					}
					if after := timeline(t); !slices.Equal(after, before) {
						t.Errorf("failed response changed artifact reads from %d to %d", len(before), len(after))
					}
				})
			}
			t.Run("direct_service", func(t *testing.T) {
				before := timeline(t)
				value, err := call(f.ctx, identity, domain.MemberCall{Name: domain.ToolReadArtifact, Input: directInput})
				if err != nil {
					t.Fatal(err)
				}
				checkRead(t, value.(domain.ToolReadArtifactResult), directRef, directBody)
				checkReceipt(t, before, directRef)
			})
		})
	}
}
