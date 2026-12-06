//go:build darwin || linux

package workspacefs

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestWriteObservedBytesPublishesBinaryAndPreservesUnaffectedBytes(t *testing.T) {
	r, dir := fixture(t)
	ctx := context.Background()
	original := bytes.Repeat([]byte{0x80, 0xff, 0, 2, 0x73}, 20_000)
	name := filepath.Join(dir, "large.bin")
	must(t, os.WriteFile(name, original, 0640))
	must(t, os.Chmod(name, 0640))
	const offset, limit = 70_003, 140_000
	before, exists, err := r.ObserveBytes(ctx, "large.bin", limit)
	must(t, err)
	chunk, err := r.ReadChunk(ctx, "large.bin", 0, 16, "")
	must(t, err)
	if !exists || !bytes.Equal(before.Data, original) || before.SHA256 != digest(string(original)) ||
		before.Revision == "" || before.Revision != chunk.Revision {
		t.Fatalf("binary observation = %d bytes, hash %s, revision %s", len(before.Data), before.SHA256, before.Revision)
	}
	changed := bytes.Clone(before.Data)
	copy(changed[offset:], []byte{0x97, 0, 0xff, 0x85})
	expected := append(bytes.Clone(original[:offset]), 0x97, 0, 0xff, 0x85)
	expected = append(expected, original[offset+4:]...)
	receipt, err := r.WriteObservedBytes(ctx, "large.bin", before, changed, limit)
	must(t, err)
	if receipt.Stage != StageDone || receipt.Effect != EffectApplied || receipt.BeforeSHA256 != digest(string(original)) ||
		receipt.AfterSHA256 != digest(string(expected)) || receipt.RecoveryPath != "" {
		t.Fatalf("binary receipt = %+v", receipt)
	}
	assertDisk(t, name, string(expected), 0640)
	assertNoStage(t, dir)
}

func TestObserveAndWriteBytesBoundAndCreate(t *testing.T) {
	r, dir := fixture(t)
	ctx := context.Background()
	value := []byte{0, 0xff, 0x80}
	if _, exists, err := r.ObserveBytes(ctx, "binary", 3); exists || err != nil {
		t.Fatalf("missing file observation: exists=%t, error=%v", exists, err)
	}
	if receipt, err := r.WriteBytes(ctx, "binary", "", value, 2); !errors.Is(err, ErrTooLarge) || receipt.Effect != EffectUnchanged {
		t.Fatalf("over-limit create = %+v, %v", receipt, err)
	}
	created, err := r.WriteBytes(ctx, "binary", "", value, 3)
	must(t, err)
	if created.Stage != StageDone || created.Effect != EffectApplied || created.AfterSHA256 != digest(string(value)) {
		t.Fatalf("create receipt = %+v", created)
	}
	if _, _, err := r.ObserveBytes(ctx, "binary", 2); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("over-limit observe = %v", err)
	}
	if denied, err := r.WriteBytes(ctx, "binary", "", []byte("old"), 3); !errors.Is(err, os.ErrExist) || denied.Effect != EffectUnchanged {
		t.Fatalf("duplicate create = %+v, %v", denied, err)
	}
	assertDisk(t, filepath.Join(dir, "binary"), string(value), 0600)
	assertNoStage(t, dir)
}

func TestWriteObservedBytesRejectsNewInodeWithIdenticalBytes(t *testing.T) {
	r, dir := fixture(t)
	ctx := context.Background()
	file := filepath.Join(dir, "target")
	payload := []byte{0x99, 0xff, 0}
	must(t, os.WriteFile(file, payload, 0600))
	before, exists, err := r.ObserveBytes(ctx, "target", 10)
	must(t, err)
	if !exists {
		t.Fatal("initial file is absent")
	}
	replacement := filepath.Join(dir, "replacement")
	must(t, os.WriteFile(replacement, payload, 0600))
	must(t, os.Rename(replacement, file))
	got, err := r.WriteObservedBytes(ctx, "target", before, []byte{0x96}, 10)
	if !errors.Is(err, ErrConflict) || got.Effect != EffectUnchanged {
		t.Fatalf("stale physical observation = %+v, %v", got, err)
	}
	assertDisk(t, file, string(payload), 0600)
	assertNoStage(t, dir)
}

func TestWriteObservedBytesRetainsUnexpectedDisplacedPreimage(t *testing.T) {
	r, dir := fixture(t)
	ctx := context.Background()
	file := filepath.Join(dir, "target")
	original, incoming, edited := []byte{0x8b, 0xff}, []byte{0x8c, 0xff}, []byte{0x8d, 0xff}
	must(t, os.WriteFile(file, original, 0600))
	before, exists, err := r.ObserveBytes(ctx, "target", 10)
	must(t, err)
	if !exists {
		t.Fatal("initial file is absent")
	}
	replacement := filepath.Join(dir, "external")
	must(t, os.WriteFile(replacement, edited, 0600))
	replaced := trustedInfo(t, replacement)
	r.io.publish = func(parent *os.Root, staged, name string, create bool) error {
		must(t, os.Rename(replacement, file))
		return publish(parent, staged, name, create)
	}
	receipt, err := r.WriteObservedBytes(ctx, "target", before, incoming, 10)
	if !errors.Is(err, ErrDisplacedPreimage) || receipt.Effect != EffectUnknown || receipt.Stage != StagePublish ||
		receipt.RecoveryPath == "" {
		t.Fatalf("uncertain exchange = %+v, %v", receipt, err)
	}
	retained := filepath.Join(dir, receipt.RecoveryPath)
	if !os.SameFile(replaced, trustedInfo(t, retained)) {
		t.Fatal("exchange did not retain the inode changed by the external writer")
	}
	assertDisk(t, retained, string(edited), 0600)
	assertDisk(t, file, string(incoming), 0600)
}

func TestByteWorkspaceOperationsProtectCredentialPathsAndKnownInodes(t *testing.T) {
	r, dir := fixture(t)
	ctx := context.Background()
	home := filepath.Join(dir, "home")
	must(t, os.Mkdir(home, 0700))
	t.Setenv("HOME", home)
	const protectedValue = "合成凭据"
	for _, config := range []struct{ homeName, envName string }{
		{"codex-config", "CODEX_HOME"}, {"pi-config", "PI_CODING_AGENT_DIR"},
	} {
		configDir := filepath.Join(dir, config.homeName)
		must(t, os.Mkdir(configDir, 0700))
		t.Setenv(config.envName, configDir)
		credential := filepath.Join(configDir, "auth.json")
		must(t, os.WriteFile(credential, []byte(protectedValue), 0600))
		alias := config.homeName + "-hardlink"
		must(t, os.Link(credential, filepath.Join(dir, alias)))
		for _, path := range []string{config.homeName + "/auth.json", alias} {
			if out, exists, err := r.ObserveBytes(ctx, path, 100); !errors.Is(err, ErrProtected) || exists || out.Data != nil {
				t.Fatalf("credential observation leaked through %s: %v", path, err)
			}
			if receipt, err := r.WriteBytes(ctx, path, digest(protectedValue), []byte("覆盖"), 100); !errors.Is(err, ErrProtected) || receipt.Effect != EffectUnchanged {
				t.Fatalf("credential replacement through %s = %+v, %v", path, receipt, err)
			}
		}
		if receipt, err := r.WriteBytes(ctx, config.homeName+"/config.json", "", []byte("{}"), 100); !errors.Is(err, ErrProtected) || receipt.Effect != EffectUnchanged {
			t.Fatalf("credential directory create = %+v, %v", receipt, err)
		}
		assertDisk(t, credential, protectedValue, 0600)
		assertNoStage(t, configDir)
	}
}
