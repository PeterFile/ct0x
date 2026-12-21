package provider

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"agentworkspace/internal/domain"
)

func namedRequest(t *testing.T, providerID, id string) domain.RunRequest {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(base, id)
	if err := os.Mkdir(home, 0700); err != nil {
		t.Fatal(err)
	}
	name := "auth.json"
	if providerID == "claude" {
		name = ".credentials.json"
	}
	if err := os.WriteFile(filepath.Join(home, name), []byte(`{"account":"`+id+`"}`+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if providerID == "pi" {
		if err := os.WriteFile(filepath.Join(home, "settings.json"), []byte(`{"defaultProvider":"openai-codex","defaultModel":"fixture"}`), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return domain.RunRequest{ProviderID: providerID, AccountID: domain.ID(id), AccountRevision: 1, AccountHome: home, SessionID: domain.ID(id), ClaimToken: "claim-" + id, CWD: t.TempDir(), Prompt: "only new input"}
}

func TestNamedAccountRejectsInvalidProfile(t *testing.T) {
	p := New("", "", t.TempDir())
	defer p.Close()
	req := namedRequest(t, "codex", "named")
	data, err := json.Marshal(req)
	if err != nil || strings.Contains(string(data), req.AccountHome) {
		t.Fatalf("account path leaked, err=%v", err)
	}
	reject := func(req domain.RunRequest) {
		t.Helper()
		r, err := p.Run(t.Context(), req, nil)
		if err == nil || r.State != domain.RunNotStarted || r.Process.PID != 0 || r.AcceptedAt != nil || r.Reason == "" {
			t.Fatalf("admission: %+v %v", r, err)
		}
	}
	bad := req
	bad.AccountID = ""
	reject(bad)
	bad = req
	bad.AccountHome = ""
	reject(bad)
	bad = req
	bad.AccountRevision = 0
	reject(bad)
	bad = req
	bad.ProviderID = "opencode"
	reject(bad)
	original := filepath.Join(req.AccountHome, "auth.json")
	other := filepath.Join(t.TempDir(), "other.json")
	if err := os.Rename(original, other); err != nil {
		t.Fatal(err)
	}
	reject(req)
	if err := os.WriteFile(original, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	reject(req)
	if err := os.Remove(original); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, original); err != nil {
		t.Fatal(err)
	}
	reject(req)
}

func TestNamedAccountConcurrentLaunch(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "unrelated")
	t.Setenv("ANTHROPIC_AUTH_TOKEN", "unrelated")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "unrelated")
	t.Setenv("CODEX_HOME", t.TempDir())
	t.Setenv("PI_CODING_AGENT_DIR", t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	for _, id := range []string{"pi", "codex", "claude"} {
		t.Run(id, func(t *testing.T) {
			shell := `#!/bin/sh
if [ -z "$OPENAI_API_KEY$ANTHROPIC_AUTH_TOKEN$CLAUDE_CODE_OAUTH_TOKEN" ]; then
    case "$1" in
        auth)
            IFS= read -r who < "$PI_CODING_AGENT_DIR/auth.json" || exit 4
            ;;
        *)
            if [ -n "$CODEX_HOME" ]; then
                [ "$HOME" = "$CODEX_HOME" ] && [ "$2" = 'cli_auth_credentials_store="file"' ] || exit 7
                source="$CODEX_HOME/auth.json"
            elif [ -n "$PI_CODING_AGENT_DIR" ]; then
                source="$PI_CODING_AGENT_DIR/auth.json"
            else
                [ "$HOME" = "$CLAUDE_CONFIG_DIR" ] || exit 5
                source="$CLAUDE_CONFIG_DIR/.credentials.json"
            fi
            IFS= read -r who < "$source" || exit 3
            printf '%s' "$who" > observed || exit 6
            ;;
    esac
fi
`
			if id == "claude" {
				shell += `IFS= read -r init || exit 2
printf '{"type":"system","subtype":"init","session_id":"claude-s1"}\n'
printf '{"type":"control_response","response":{"subtype":"success","request_id":"init","response":{"claude_code_version":"2.1.331","models":[]}}}\n'
IFS= read -r turn || exit 2
printf '{"type":"result","subtype":"success","session_id":"claude-s1","is_error":false,"result":"答复"}\n'
`
			} else {
				shell += fmt.Sprintf("exec %q -test.run '^TestProviderFixture$' -- %s account \"$@\"\n", os.Args[0], id)
			}
			p := New("", "", t.TempDir())
			defer p.Close()
			if id == "claude" {
				root := t.TempDir()
				path := filepath.Join(root, "claude")
				if err := os.WriteFile(path, []byte(shell), 0700); err != nil {
					t.Fatal(err)
				}
				t.Setenv("PATH", root+":/usr/bin:/bin")
				p.rememberExecutable(&executableBinding{selection: domain.ProviderSelection{ID: "claude", Path: path}})
			} else {
				path := packageFixture(t, id, shell)
				if id == "pi" {
					p.piPath = path
				} else {
					p.codexPath = path
				}
				status, err := p.ProbeProvider(t.Context(), id)
				if err != nil || status.Install != domain.InstallPresent {
					t.Fatalf("%+v err=%v", status, err)
				}
			}
			var wg sync.WaitGroup
			for _, alias := range []string{"alice", "bob"} {
				req := namedRequest(t, id, alias)
				wg.Go(func() {
					r, err := p.Run(t.Context(), req, nil)
					observed, readErr := os.ReadFile(filepath.Join(req.CWD, "observed"))
					if err != nil || r.State != domain.RunSucceeded || r.Text != "答复" || readErr != nil || string(observed) != `{"account":"`+alias+`"}` {
						t.Errorf("account %s observed=%q, state=%s reason=%q err=%v, read=%v", alias, observed, r.State, r.Reason, err, readErr)
					}
				})
			}
			wg.Wait()
		})
	}
}
