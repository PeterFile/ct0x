package provider

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/proc"
)

func TestDarwinCodexProofCacheInvalidation(t *testing.T) {
	var cache darwinCodexProofCache
	initial := darwinCodexProbeKey{binary: executableFile{path: "/fixture/bin/codex", inode: 100},
		manifest: executableFile{inode: 200}, helper: executableFile{inode: 300}, abi: "fixture-v1", stageDevice: 47}
	for _, test := range []struct {
		name string
		edit func(*darwinCodexProbeKey)
	}{
		{"binary", func(key *darwinCodexProbeKey) { key.binary.inode++ }},
		{"manifest", func(key *darwinCodexProbeKey) { key.manifest.inode++ }},
		{"helper", func(key *darwinCodexProbeKey) { key.helper.inode++ }},
		{"sandbox", func(key *darwinCodexProbeKey) { key.abi += "-changed" }},
		{"volume", func(key *darwinCodexProbeKey) { key.stageDevice++ }},
	} {
		t.Run(test.name, func(t *testing.T) {
			var calls int
			current := initial
			probe := func(context.Context) (darwinCodexProof, error) {
				calls++
				return darwinCodexProof{key: current}, nil
			}
			check := func(want int) {
				t.Helper()
				proof, err := cache.check(context.Background(), current, probe)
				if err != nil || calls != want || proof.key != current {
					t.Fatalf("proof=%+v, error=%v, probes=%d, want probes=%d", proof, err, calls, want)
				}
			}
			check(1)
			check(1)
			test.edit(&current)
			check(2)
			check(2)
		})
	}
}

func TestDarwinCodexProofTimeoutIsRetried(t *testing.T) {
	var cache darwinCodexProofCache
	key := darwinCodexProbeKey{binary: executableFile{path: "/fixture/bin/codex"}}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	_, err := cache.check(ctx, key, func(ctx context.Context) (darwinCodexProof, error) {
		<-ctx.Done()
		return darwinCodexProof{key: key}, nil
	})
	if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(darwinCodexCapabilityError(err).Message, "暂存协商超时") {
		t.Fatalf("timeout did not fail closed in Chinese: %v", err)
	}
	calls := 0
	for range 2 {
		_, err := cache.check(context.Background(), key, func(context.Context) (darwinCodexProof, error) {
			calls++
			return darwinCodexProof{key: key}, nil
		})
		if err != nil || calls != 1 {
			t.Fatalf("timed-out proof was reused or successful proof was not cached: %v, %d probes", err, calls)
		}
	}
}

func TestDarwinCodexStageRejectsReplacement(t *testing.T) {
	root := t.TempDir()
	source, dest := filepath.Join(root, "source"), filepath.Join(root, "dest")
	if err := os.WriteFile(source, []byte("first"), 0600); err != nil {
		t.Fatal(err)
	}
	before, err := executableStat(source)
	if err != nil {
		t.Fatal(err)
	}
	digest, err := codexArtifactDigest(context.Background(), before)
	if err != nil {
		t.Fatal(err)
	}
	replacement := filepath.Join(root, "different")
	if err := os.WriteFile(replacement, []byte("other"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(replacement, source); err != nil {
		t.Fatal(err)
	}
	after, err := executableStat(source)
	if err != nil {
		t.Fatal(err)
	}
	for index, stamp := range []executableFile{before, after} {
		output := []string{dest + "-old", dest + "-new"}[index]
		if err := stageDarwinCodexArtifact(context.Background(), stamp, output, &digest); !errors.Is(err, executableChanged) {
			t.Fatalf("staged replacement fulfilled the prior proof: %v", err)
		}
	}
}

func TestDarwinNativeCodexInstalledStagedCapability(t *testing.T) {
	stable, alpha := os.Getenv("AW_NATIVE_CODEX_EXECUTABLE"), os.Getenv("AW_NATIVE_CODEX_REJECT_EXECUTABLE")
	if stable == "" || alpha == "" {
		t.Skip("provide the installed compatible and packaged incompatible Codex fixture paths")
	}
	darwinCodexProofs.mu.Lock()
	darwinCodexProofs.entries = nil
	darwinCodexProofs.mu.Unlock()
	root := darwinCodexFixtureDirectory(t)
	defer func() {
		pending, _ := filepath.Glob(filepath.Join(root, "runtime", "probe-*"))
		if len(pending) != 0 {
			t.Logf("retained staged directory with an uncertain process group: %s", root)
			return
		}
		_ = os.RemoveAll(root)
	}()
	home := filepath.Join(root, "host")
	if err := os.Mkdir(home, 0700); err != nil {
		t.Fatal(err)
	}
	const fixture = "never-imported-credential-fixture"
	t.Setenv("CODEX_HOME", home)
	t.Setenv("OPENAI_API_KEY", fixture)
	auth := filepath.Join(home, "auth.json")
	if err := os.WriteFile(auth, []byte(fixture), 0600); err != nil {
		t.Fatal(err)
	}
	runRoot := filepath.Join(root, "runtime")
	deadline, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	_, err := checkDarwinCodexCapability(deadline, stable, runRoot)
	cancel()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("real staged probe did not respect the caller deadline: %v", err)
	}
	for _, test := range []struct {
		label, path string
		ready       bool
	}{{"compatible", stable, true}, {"incompatible", alpha, false}} {
		t.Run(test.label, func(t *testing.T) {
			canonical, err := filepath.EvalSymlinks(test.path)
			if err != nil {
				t.Fatal(err)
			}
			version, _ := proc.ExecutableMetadata("codex", canonical)
			readiness := codexInstalledNativeReadiness(context.Background(), version, canonical, runRoot)
			if readiness.Ready || !readiness.Pending {
				t.Fatalf("uncached discovery did not return pending: %+v", readiness)
			}
			cold, cancel := context.WithTimeout(context.Background(), darwinCodexColdProbeLimit)
			defer cancel()
			start := time.Now()
			proof, err := checkDarwinCodexCapability(cold, canonical, runRoot)
			t.Logf("Codex installed metadata %q cold staged in %s: %v", version, time.Since(start), err)
			if !test.ready {
				reason := darwinCodexCapabilityError(err)
				if err == nil || errors.Is(err, context.DeadlineExceeded) || reason.Code != domain.Unavailable || !strings.Contains(reason.Message, "暂存") {
					t.Fatalf("incompatible staged start needs a protocol rejection with a Chinese reason: reason=%+v error=%v", reason, err)
				}
				return
			}
			if err != nil || proof.appRPC == 0 || proof.helperRPC == 0 || proof.staging == 0 {
				t.Fatalf("missing bounded staged receipt: %v", err)
			}
			t.Logf("staging=%s actual helper=%s staged app/worker=%s", proof.staging, proof.helperRPC, proof.appRPC)
			start = time.Now()
			warm, err := requireDarwinCodexCapability(context.Background(), canonical, runRoot)
			if err != nil || warm != proof {
				t.Fatalf("warm launch did not reuse the verified staged receipt: %v", err)
			}
			if status := codexInstalledNativeReadiness(context.Background(), version, canonical, runRoot); !status.Ready || status.Pending {
				t.Fatalf("warm discovery did not expose the staged receipt: %+v", status)
			}
			t.Logf("warm capability cache reuse=%s", time.Since(start))
			rebind, cancelRebind := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancelRebind()
			start = time.Now()
			if err := stageDarwinCodexArtifact(rebind, proof.key.binary, filepath.Join(root, "rebind-codex"), &warm.binarySHA); err != nil ||
				warm.binarySHA != proof.binarySHA {
				t.Fatalf("warm production artifact did not bind to the cold-negotiated digest: %v", err)
			}
			t.Logf("warm artifact staging and digest rebind=%s", time.Since(start))
		})
	}
	if data, err := os.ReadFile(auth); err != nil || string(data) != fixture {
		t.Fatal("native capability probe touched its synthetic host credential")
	}
}
