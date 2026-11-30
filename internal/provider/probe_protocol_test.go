package provider

import (
	"context"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestSemverVersionGating(t *testing.T) {
	piCases := []struct {
		ver  string
		want bool
	}{
		{"", false},
		{"v1.5.2", false},
		{"1.5.2-rc1", false},
		{"01.5.2", false},
		{"1.5", false},
		{"1.5.2.1", false},
		{"1.5.1", false},
		{"1.5.2", true},
		{"1.5.3", true},
		{"1.6.0", true},
		{"2.0.0", true},
	}
	for _, tc := range piCases {
		if got := SupportsPiVersion(tc.ver); got != tc.want {
			t.Fatalf("SupportsPiVersion(%q) = %v, want %v", tc.ver, got, tc.want)
		}
	}

	codexCases := []struct {
		ver  string
		want bool
	}{
		{"", false},
		{"codex-cli 0.172.0", false},
		{"v0.172.0", false},
		{"0.172.0-rc.1", false},
		{"0.171.9", false},
		{"0.172.0", true},
		{"0.172.1", true},
		{"0.173.0", true},
		{"1.0.0", true},
	}
	for _, tc := range codexCases {
		if got := SupportsCodexVersion(tc.ver); got != tc.want {
			t.Fatalf("SupportsCodexVersion(%q) = %v, want %v", tc.ver, got, tc.want)
		}
	}
}

func TestProtocolProbeFixtures(t *testing.T) {
	piOK := executable(t, filepath.Join(t.TempDir(), Pi), "case \"$*\" in\n--version) printf '1.5.2';;\n'--offline --no-extensions --help') printf 'pi --mode -e --extension --no-builtin-tools --tools';;\n*) exit 92;;\nesac")
	piMissingFlag := executable(t, filepath.Join(t.TempDir(), Pi), "case \"$*\" in\n--version) printf '1.5.2';;\n'--offline --no-extensions --help') printf 'pi --mode';;\n*) exit 92;;\nesac")
	codexOK := executable(t, filepath.Join(t.TempDir(), Codex), "case \"$*\" in\n--version) printf 'codex-cli 0.172.0';;\n'app-server --help') printf 'Usage: codex app-server --listen stdio://';;\n*) exit 92;;\nesac")
	codexMissingFlag := executable(t, filepath.Join(t.TempDir(), Codex), "case \"$*\" in\n--version) printf 'codex-cli 0.172.0';;\n'app-server --help') printf 'Usage: codex app-server';;\n*) exit 92;;\nesac")

	r := Runner{Timeout: 5 * time.Second}
	ctx := context.Background()

	p := r.Probe(ctx, Discover(Search{Explicit: []Location{{Pi, piOK}}})[0], VersionProbe)
	p = r.Probe(ctx, p, ProtocolProbe)
	if !ProtocolProbeOK(p) {
		t.Fatalf("expected Pi ProtocolProbeOK, evidence=%+v", p.Evidence)
	}

	pOld := Provider{ID: "pi_old", Name: Pi, Path: piOK, Version: "1.5.1", Installation: Installed}
	pOld = r.Probe(ctx, pOld, ProtocolProbe)
	if ProtocolProbeOK(pOld) {
		t.Fatalf("expected old Pi version to fail ProtocolProbe")
	}

	pBad := r.Probe(ctx, Discover(Search{Explicit: []Location{{Pi, piMissingFlag}}})[0], VersionProbe)
	pBad = r.Probe(ctx, pBad, ProtocolProbe)
	if ProtocolProbeOK(pBad) {
		t.Fatalf("expected missing Pi help flags to fail ProtocolProbe")
	}

	c := r.Probe(ctx, Discover(Search{Explicit: []Location{{Codex, codexOK}}})[0], VersionProbe)
	c = r.Probe(ctx, c, ProtocolProbe)
	if !ProtocolProbeOK(c) {
		t.Fatalf("expected Codex ProtocolProbeOK, evidence=%+v", c.Evidence)
	}

	cBad := r.Probe(ctx, Discover(Search{Explicit: []Location{{Codex, codexMissingFlag}}})[0], VersionProbe)
	cBad = r.Probe(ctx, cBad, ProtocolProbe)
	if ProtocolProbeOK(cBad) {
		t.Fatalf("expected missing Codex help flags to fail ProtocolProbe")
	}
}

func TestRealCLIProtocolProbeZeroPaid(t *testing.T) {
	r := Runner{Timeout: 10 * time.Second}
	ctx := context.Background()

	if piPath, err := exec.LookPath("pi"); err == nil {
		t.Run("real_pi", func(t *testing.T) {
			p := Discover(Search{Explicit: []Location{{Pi, piPath}}})[0]
			p = r.Probe(ctx, p, VersionProbe)
			if !SupportsPiVersion(p.Version) {
				t.Fatalf("real pi version %q < %s", p.Version, MinPiVersion)
			}
			p = r.Probe(ctx, p, ProtocolProbe)
			if !ProtocolProbeOK(p) {
				t.Fatalf("real pi protocol probe failed: %+v", p.Evidence)
			}
		})
	}

	if codexPath, err := exec.LookPath("codex"); err == nil {
		t.Run("real_codex", func(t *testing.T) {
			c := Discover(Search{Explicit: []Location{{Codex, codexPath}}})[0]
			c = r.Probe(ctx, c, VersionProbe)
			if !SupportsCodexVersion(c.Version) {
				t.Fatalf("real codex version %q < %s", c.Version, MinCodexVersion)
			}
			c = r.Probe(ctx, c, ProtocolProbe)
			if !ProtocolProbeOK(c) {
				t.Fatalf("real codex protocol probe failed: %+v", c.Evidence)
			}
		})
	}
}
