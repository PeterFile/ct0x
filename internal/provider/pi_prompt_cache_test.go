package provider

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPiPromptCacheProofBelongsToCurrentTurn(t *testing.T) {
	run := piRun{dir: t.TempDir()}
	if cache := run.armPromptCache(""); cache != nil {
		t.Fatal("no-key run armed cache evidence")
	}
	first := run.armPromptCache("platform-session")
	if first == nil {
		t.Fatal("could not prepare cache binding")
	}
	proof := filepath.Join(run.dir, piPromptCacheApplied)
	if err := os.WriteFile(proof, []byte(first.nonce), 0600); err != nil {
		t.Fatal(err)
	}
	if got, clean := first.finish(); got == nil || !*got || !clean {
		t.Fatalf("applied evidence = %v, cleaned = %t", got, clean)
	}
	if glob, err := filepath.Glob(filepath.Join(run.dir, "prompt-cache-*")); err != nil || len(glob) != 0 {
		t.Fatalf("retired turn has cache files: %v, %v", glob, err)
	}
	second := run.armPromptCache("platform-session")
	if second == nil {
		t.Fatal("could not arm next turn")
	}
	if err := os.WriteFile(proof, []byte(first.nonce), 0600); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "proof")
	if err := os.WriteFile(outside, []byte(second.nonce), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(run.dir, piPromptCacheUnchanged)); err != nil {
		t.Fatal(err)
	}
	if got, clean := second.finish(); got != nil || !clean {
		t.Fatalf("wrong-turn or symlink produced evidence: %v, cleaned = %t", got, clean)
	}
}
