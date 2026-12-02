package provider

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testNativeSessionAdapter(name, extension string, config NativeMemberToolConfig, names []string, ref *NativeSessionReference, binding []byte) Adapter {
	if name == Pi {
		return NewPiNativeSessionMemberToolAdapter(extension, config, names, PiSessionOptions{Resume: ref, Binding: binding})
	}
	return NewCodexAppServerNativeSessionMemberToolAdapter(config, names, CodexAppServerSessionOptions{Resume: ref, Binding: binding})
}

func testIssuedMemberConfig(t *testing.T, path string) NativeMemberToolConfig {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return NativeMemberToolConfig{Path: path, SHA256: sha256.Sum256(data)}
}

func TestNativeSessionAdapterCodexUsesSnapshotAfterChildStarts(t *testing.T) {
	const alternateToken = "SYNTHETIC-MEMBER-TOKEN-MUST-NOT-PEEK"
	selected, path, request := appServerMemberFixture(t, "normal")
	config := testIssuedMemberConfig(t, path)
	t.Setenv("FIXTURE_CODEX_PROCESS", selected.Path)
	t.Setenv("FIXTURE_REWRITE_PATH", path)
	t.Setenv("FIXTURE_REWRITE_BYTES", strings.NewReplacer(memberToolTestToken, alternateToken, ":1/", ":2/").Replace(memberToolTestConfig))
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CODEX_HOME", t.TempDir())
	// This shell runs only after the final Go file check.
	selected.Path = executable(t, filepath.Join(t.TempDir(), "fixture-codex"), `
printf '%s' "$FIXTURE_REWRITE_BYTES" > "$FIXTURE_REWRITE_PATH" || exit 51
exec "$FIXTURE_CODEX_PROCESS" "$@"`)
	var err error
	request.CWD, err = filepath.EvalSymlinks(request.CWD)
	if err != nil {
		t.Fatal(err)
	}
	e, err := testNativeSessionAdapter(Codex, "", config, []string{"read_channel"}, nil, nil).NewExecutor(selected, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	var events []Event
	got := e.Execute(context.Background(), request, func(event Event) error { events = append(events, event); return nil })
	if !got.Started || !got.DirectChildReaped {
		t.Fatal("synthetic AppServer did not observe the native bootstrap")
	}
	// The existing AppServer fixture marks correct token-env binding. Its RPC
	// transcript must likewise retain the original endpoint, not reopen the path.
	if _, err := os.Stat(filepath.Join(request.CWD, "child-token-bound")); err != nil {
		t.Fatal("synthetic child did not receive the issued token snapshot")
	}
	frames, err := os.ReadFile(filepath.Join(request.CWD, "client.jsonl"))
	if err != nil || !bytes.Contains(frames, []byte(`"url":"http://127.0.0.1:1/api/v1/member-tools/mcp"`)) || bytes.Contains(frames, []byte(`http://127.0.0.1:2/api/`)) {
		t.Fatal("synthetic child did not receive the issued endpoint snapshot")
	}
	visible, err := json.Marshal(struct {
		Receipt ExecutionReceipt
		Events  []Event
	}{got, events})
	if err != nil {
		t.Fatal(err)
	}
	visible = append(visible, frames...)
	for _, log := range []string{got.StdoutPath, got.StderrPath} {
		data, err := os.ReadFile(log)
		if err != nil {
			t.Fatal(err)
		}
		visible = append(visible, data...)
	}
	for _, value := range []string{path, memberToolTestToken, alternateToken, hex.EncodeToString(config.SHA256[:])} {
		if bytes.Contains(visible, []byte(value)) {
			t.Fatal("Codex bootstrap leaked config material into the receipt, protocol or lifecycle logs")
		}
	}
}

func TestCodexNativeTextSessionProfileSupported(t *testing.T) {
	selected := Provider{Name: Codex, Version: "0.172.0", Path: "/configured/codex"}
	if !CodexNativeTextSessionProfileSupported(selected, "explicit-model", "") {
		t.Fatal("exact declared native text profile was rejected")
	}
	for _, invalid := range []struct{ name, version, path, model, thinking string }{
		{Pi, "1.5.2", selected.Path, "explicit-model", ""},
		{Codex, "0.171.9", selected.Path, "explicit-model", ""},
		{Codex, selected.Version, "relative", "explicit-model", ""},
		{Codex, selected.Version, "/configured/../codex", "explicit-model", ""},
		{Codex, selected.Version, selected.Path, "", ""},
		{Codex, selected.Version, selected.Path, "model\tname", ""},
		{Codex, selected.Version, selected.Path, "model\xff", ""},
		{Codex, selected.Version, selected.Path, "explicit-model", "high"},
	} {
		p := Provider{Name: invalid.name, Version: invalid.version, Path: invalid.path}
		if CodexNativeTextSessionProfileSupported(p, invalid.model, invalid.thinking) {
			t.Fatal("unsupported declared Codex profile was promoted")
		}
	}
}

// Version fixtures only: constructing a native adapter must not launch a CLI.
func TestNativeSessionAdaptersExplicitFreshCaptureAndFrozenInput(t *testing.T) {
	selected, extension, path := memberToolFiles(t, `: > "$0.invoked"; exit 99`)
	config := testIssuedMemberConfig(t, path)
	for _, name := range []string{Codex, Pi} {
		t.Run(name, func(t *testing.T) {
			p := selected
			selection := AdapterSelection{ID: PiMemberToolAdapterID, Protocol: PiExtensionProtocol}
			if name == Codex {
				p.Name, p.Version = Codex, "0.172.0"
				selection = AdapterSelection{ID: CodexAppServerAdapterID, Protocol: CodexAppServerProtocol}
			}
			names := []string{"list_members", "read_channel", "send_message", "create_member", "search_history", "read_history"}
			binding := []byte(`{"current":1}`)
			adapter := testNativeSessionAdapter(name, extension, config, names, nil, binding)
			binding[11] = '9'
			names[0] = "workspace_write"
			registry, err := NewAdapterRegistry(AdapterRegistration{ID: selection.ID, Protocol: selection.Protocol, Adapter: adapter})
			if err != nil {
				t.Fatal(err)
			}
			e, err := registry.NewExecutor(selection, p, 0, CapabilityPlatformTools, CapabilityTerminalEvidence, CapabilityNativeResume)
			if err != nil || e == nil {
				t.Fatalf("fresh-and-capture construction failed: %v", err)
			}
			var captured []byte
			if name == Pi {
				opts := e.(piExecutor).piSession
				if opts == nil || opts.resume != nil {
					t.Fatal("explicit opt-in constructed legacy Pi, not fresh-and-capture")
				}
				captured = opts.binding
			} else {
				opts := e.(codexAppServerMemberToolExecutor).sessionOptions
				if opts == nil || opts.Resume != nil {
					t.Fatal("explicit opt-in constructed legacy Codex, not fresh-and-capture")
				}
				captured = opts.Binding
			}
			if !bytes.Equal(captured, []byte(`{"current":1}`)) {
				t.Fatal("adapter retained caller-owned binding bytes")
			}
			caps, err := registry.Capabilities(selection, p)
			if err != nil || !caps.Supports(CapabilityNativeResume) || !caps.Supports(CapabilityPlatformTools) || !caps.Supports(CapabilityTerminalEvidence) ||
				caps.Steer != SupportUnsupported || caps.Cancel != SupportUnsupported || caps.PermissionInteraction != SupportUnsupported {
				t.Fatalf("wrong capability report for the native text builder: %+v, %v", caps, err)
			}
			if _, err := DefaultAdapterRegistry().Capabilities(selection, p); err == nil {
				t.Fatal("opt-in adapter registered by default")
			}
		})
	}
	if _, err := os.Stat(selected.Path + ".invoked"); !os.IsNotExist(err) {
		t.Fatal("adapter construction launched the sentinel CLI")
	}
}

func TestNativeSessionAdaptersNeverFallbackOrAcceptFileProfile(t *testing.T) {
	p, extension, path := memberToolFiles(t, `exit 99`)
	config := testIssuedMemberConfig(t, path)
	for _, name := range []string{Codex, Pi} {
		t.Run(name, func(t *testing.T) {
			selected := p
			if name == Codex {
				selected.Name, selected.Version = Codex, "0.172.0"
			}
			names := []string{"read_channel"}
			ref := &NativeSessionReference{Version: NativeSessionReferenceVersion, Binding: []byte(`{"old":1}`)}
			adapter := testNativeSessionAdapter(name, extension, config, names, ref, nil)
			ref.Binding[7] = '2'
			frozen := adapter.(nativeSessionMemberToolAdapter)
			if name == Pi && !bytes.Equal(frozen.pi.Resume.Binding, []byte(`{"old":1}`)) || name == Codex && !bytes.Equal(frozen.codex.Resume.Binding, []byte(`{"old":1}`)) {
				t.Fatal("adapter did not copy historical binding")
			}
			if e, err := adapter.NewExecutor(selected, 0); err == nil || e != nil {
				t.Fatal("invalid explicit resume silently constructed a fresh executor")
			}
			file := testNativeSessionAdapter(name, extension, config, WorkspaceWorkerToolNames(), nil, nil)
			if _, err := file.Capabilities(selected); err == nil {
				t.Fatal("file worker was mislabeled as a text-session profile")
			}
			if e, err := file.NewExecutor(selected, 0); err == nil || e != nil {
				t.Fatal("direct construction bypassed the text-profile gate")
			}
			a := testNativeSessionAdapter(name, extension, config, names, nil, nil)
			badVersion, badPath := selected, selected
			badVersion.Version, badPath.Path = "future", "relative"
			for _, invalid := range []Provider{badVersion, badPath} {
				if _, err := a.Capabilities(invalid); err == nil {
					t.Fatal("unknown version/path promoted native support")
				}
			}
			unsealed := testNativeSessionAdapter(name, extension, NativeMemberToolConfig{Path: path}, names, nil, []byte(`{"current":1}`))
			if e, err := unsealed.NewExecutor(selected, 0); err == nil || e != nil {
				t.Fatal("a private path alone was allowed to construct a runtime-bound executor")
			}
			legacy := NewPiMemberToolAdapter(extension, path, names)
			if name == Codex {
				legacy = NewCodexAppServerMemberToolAdapter(path, names)
			}
			caps, err := legacy.Capabilities(selected)
			if err != nil || caps.NativeResume != SupportUnsupported || caps.Steer != SupportUnsupported {
				t.Fatal("new opt-in changed legacy adapter behavior")
			}
		})
	}
}
