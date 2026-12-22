package provider

import (
	"crypto/sha256"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func TestDarwinPiProbeIsolatedCommandBlocksHostAndNetwork(t *testing.T) {
	base := canonicalPath(t.TempDir())
	home := filepath.Join(base, "home")
	sshDir := filepath.Join(home, ".ssh")
	source := filepath.Join(base, "pi-source")
	probeDir := filepath.Join(base, "probe")
	siblings := filepath.Join(base, "siblings")
	for _, d := range []string{sshDir, source, filepath.Join(probeDir, "pi-home"), siblings} {
		if err := os.MkdirAll(d, 0700); err != nil {
			t.Fatal(err)
		}
	}
	sshSecret := filepath.Join(sshDir, "id_rsa")
	if err := os.WriteFile(sshSecret, []byte("PRIVATE-SSH-KEY"), 0600); err != nil {
		t.Fatal(err)
	}
	authFile := filepath.Join(source, "auth.json")
	authBytes := []byte(`{"provider":{"key":"synthetic"}}`)
	if err := os.WriteFile(authFile, authBytes, 0600); err != nil {
		t.Fatal(err)
	}
	authBefore := sha256.Sum256(authBytes)
	piHomeAuth := filepath.Join(probeDir, "pi-home", "auth.json")
	if err := os.Symlink(authFile, piHomeAuth); err != nil {
		t.Fatal(err)
	}
	siblingFile := filepath.Join(siblings, "secret.txt")
	if err := os.WriteFile(siblingFile, []byte("sibling-secret"), 0600); err != nil {
		t.Fatal(err)
	}
	var networkHits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		networkHits.Add(1)
		_, _ = io.WriteString(w, "reached")
	}))
	defer server.Close()

	writtenFile := filepath.Join(probeDir, "probe-ok.txt")
	cmd := piProbeIsolatedCommand(inspectExecutable("pi", canonicalPath("/bin/bash")), []string{
		"-c", `
if cat "$1" 2>/dev/null; then exit 61; fi
if cat "$4" 2>/dev/null; then exit 69; fi
if (printf mutated > "$2") 2>/dev/null; then exit 62; fi
if (printf mutated > "$3") 2>/dev/null; then exit 63; fi
if (printf mutated > "$5/escape.txt") 2>/dev/null; then exit 64; fi
if /usr/bin/curl -fsS --connect-timeout 1 --max-time 2 "$6" 2>/dev/null; then exit 65; fi
got=$(cat "$2") || exit 66
[ "$got" = '{"provider":{"key":"synthetic"}}' ] || exit 67
printf ok > "$7" || exit 68
`, "fixture", sshSecret, authFile, piHomeAuth, siblingFile, siblings, server.URL, writtenFile,
	}, probeDir, source)
	cmd.Dir = probeDir
	cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + home, "TMPDIR=" + probeDir, "LC_ALL=C"}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("darwin piProbeIsolatedCommand boundary check failed: %v\n%s", err, out)
	}
	if networkHits.Load() != 0 {
		t.Fatalf("offline pi probe reached loopback server %d times", networkHits.Load())
	}
	if got, err := os.ReadFile(authFile); err != nil || sha256.Sum256(got) != authBefore {
		t.Fatalf("pi probe modified auth.json: %v", err)
	}
	if got, err := os.ReadFile(writtenFile); err != nil || string(got) != "ok" {
		t.Fatalf("writable probe dir failed: %q, %v", got, err)
	}
}
