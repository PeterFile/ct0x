package platform

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"agentworkspace/internal/domain"
)

func relayTestStepFiles(t *testing.T, s *Service, input, output string, data []byte) (*relayWorkspace, string) {
	t.Helper()
	dir, key := relayTestWork(t, s)
	w, err := newRelayWorkspace(dir, key, input, output, data)
	relayFSCheck(t, err)
	t.Cleanup(w.Close)
	return w, filepath.Join(dir, output)
}

func TestRelayWorkspaceStepFiles(t *testing.T) {
	s := relayWorkService(t)
	first, original := relayTestStepFiles(t, s, "", "step-1.md", nil)
	info, err := os.Stat(original)
	relayFSCheck(t, err)
	if info.Mode() != 0600 || info.Size() != 0 {
		t.Fatal("first step did not reserve a private empty output")
	}
	relayFSCheck(t, first.Check())
	relayFSCheck(t, first.Check())
	want := bytes.Repeat([]byte("a"), 1<<20)
	relayFSCheck(t, os.WriteFile(original, want, 0600))
	data, err := first.Collect()
	relayFSCheck(t, err)
	relayFSCheck(t, os.WriteFile(original, []byte("原件已改变"), 0600))
	if !bytes.Equal(data, want) {
		t.Fatal("collected data differs from approved output")
	}
	second, output := relayTestStepFiles(t, s, "step-1.md", "review.txt", data)
	data[0] ^= 1
	input := filepath.Join(filepath.Dir(output), "step-1.md")
	copyInfo, err := os.Stat(input)
	relayFSCheck(t, err)
	if os.SameFile(info, copyInfo) || copyInfo.Mode() != 0400 {
		t.Fatal("expected an independent read-only copy")
	}
	copied, err := os.ReadFile(input)
	relayFSCheck(t, err)
	if !bytes.Equal(copied, want) {
		t.Fatal("second step received different bytes")
	}
	relayFSCheck(t, second.Check())
	result := "审校\t完成\r\n"
	relayFSCheck(t, os.WriteFile(output, []byte(result), 0600))
	got, err := second.Collect()
	relayFSCheck(t, err)
	if string(got) != result {
		t.Fatal("text changed on collection")
	}
}

func TestRelayWorkspaceManifest(t *testing.T) {
	s := relayWorkService(t)
	invalid := func(input, output string, data []byte) {
		t.Helper()
		dir, key := relayTestWork(t, s)
		w, err := newRelayWorkspace(dir, key, input, output, data)
		if err == nil || w != nil {
			t.Fatalf("accepted manifest %q / %q", input, output)
		}
		relayAssertEmpty(t, dir)
	}
	for _, name := range []string{
		"", "..", "../draft.md", filepath.Join(s.cfg.DataDir, "outside.md"), ".draft.md",
		"sub/draft.md", "sub\\draft.md", "x\x00.md", "x\n.md", "x\u200b.md", "e\u0301.md",
		"data.csv", "DATA.csv", "draft.html", "draft.MD", "a.b.md", strings.Repeat("a", 253) + ".md",
	} {
		invalid("data.csv", name, []byte("source"))
	}
	invalid("../data.csv", "draft.md", []byte("source"))
	invalid("", "draft.md", []byte("unexpected"))
	for _, data := range [][]byte{nil, []byte(" \n\t"), {0}, {255}, {27}, bytes.Repeat([]byte("a"), 1<<20+1)} {
		invalid("data.csv", "draft.md", data)
	}
}

func TestRelayWorkspaceBeforeLaunch(t *testing.T) {
	for _, change := range []string{"prewritten", "replaced-input", "extra", "cancel", "unchecked"} {
		t.Run(change, func(t *testing.T) {
			w, out := relayTestStepFiles(t, relayWorkService(t), "data.csv", "draft.md", []byte("a,1"))
			dir := filepath.Dir(out)
			switch change {
			case "prewritten":
				relayFSCheck(t, os.WriteFile(out, []byte("early"), 0600))
			case "replaced-input":
				in := filepath.Join(dir, "data.csv")
				relayFSCheck(t, os.Rename(in, dir+"-old"))
				relayFSCheck(t, os.WriteFile(in, []byte("a,1"), 0400))
			case "extra":
				relayFSCheck(t, os.WriteFile(filepath.Join(dir, "extra"), []byte("extra"), 0600))
			case "cancel":
				relayFSCheck(t, w.Check())
				w.Close()
			case "unchecked":
				relayFSCheck(t, os.WriteFile(out, []byte("early"), 0600))
			}
			if change != "unchecked" && w.Check() == nil {
				t.Fatal("permitted launch")
			}
			if got, err := w.Collect(); err == nil || got != nil || w.Check() == nil {
				t.Fatal("collected or reopened a stopped workspace")
			}
		})
	}
}

func TestRelayWorkspaceCollect(t *testing.T) {
	for _, change := range []string{
		"work-replaced", "work-symlink", "work-permissions", "extra",
		"input-edited", "input-linked", "input-permissions", "output-permissions",
		"output-replaced", "output-linked", "output-symlink", "missing", "empty",
		"blank", "nul", "control", "invalid-utf8", "too-large",
	} {
		t.Run(change, func(t *testing.T) {
			w, out := relayTestStepFiles(t, relayWorkService(t), "data.csv", "draft.md", []byte("a,1"))
			dir := filepath.Dir(out)
			in, old := filepath.Join(dir, "data.csv"), dir+"-old"
			relayFSCheck(t, w.Check())
			write := func(data string) { relayFSCheck(t, os.WriteFile(out, []byte(data), 0600)) }
			write("draft")
			switch change {
			case "work-replaced", "work-symlink":
				relayFSCheck(t, os.Rename(dir, old))
				if change == "work-symlink" {
					relayFSCheck(t, os.Symlink(old, dir))
				} else {
					relayFSCheck(t, os.Mkdir(dir, 0700))
					relayFSCheck(t, os.WriteFile(in, []byte("a,1"), 0400))
					write("draft")
				}
			case "work-permissions":
				relayFSCheck(t, os.Chmod(dir, 0750))
			case "extra":
				relayFSCheck(t, os.WriteFile(filepath.Join(dir, "extra"), []byte("extra"), 0600))
			case "input-edited":
				relayFSCheck(t, os.Chmod(in, 0600))
				relayFSCheck(t, os.WriteFile(in, []byte("b,2"), 0600))
				relayFSCheck(t, os.Chmod(in, 0400))
			case "input-linked":
				relayFSCheck(t, os.Link(in, old))
			case "input-permissions":
				relayFSCheck(t, os.Chmod(in, 0600))
			case "output-permissions":
				relayFSCheck(t, os.Chmod(out, 0644))
			case "output-replaced":
				relayFSCheck(t, os.Rename(out, old))
				write("draft")
			case "output-linked":
				relayFSCheck(t, os.Link(out, old))
			case "output-symlink":
				relayFSCheck(t, os.Rename(out, old))
				relayFSCheck(t, os.Symlink(old, out))
			case "missing":
				relayFSCheck(t, os.Remove(out))
			case "empty":
				write("")
			case "blank":
				write(" \t\r\n")
			case "nul":
				write("a\x00")
			case "control":
				write("a\x1b")
			case "invalid-utf8":
				write("a\xff")
			case "too-large":
				write(strings.Repeat("a", 1<<20+1))
			}
			if got, err := w.Collect(); !errors.Is(err, domain.PreconditionFailed) || got != nil || w.Check() == nil {
				t.Fatal("collected or reopened an invalid workspace")
			}
		})
	}
}

func TestRelayWorkspaceCollectOnce(t *testing.T) {
	w, out := relayTestStepFiles(t, relayWorkService(t), "", "data.csv", nil)
	relayFSCheck(t, w.Check())
	relayFSCheck(t, os.WriteFile(out, []byte("a,1"), 0600))
	var group sync.WaitGroup
	results := make(chan string, 8)
	for range cap(results) {
		group.Go(func() {
			data, err := w.Collect()
			if err == nil {
				results <- string(data)
			} else if data != nil || !errors.Is(err, domain.PreconditionFailed) {
				t.Errorf("unexpected failure: %v", err)
			}
		})
	}
	group.Wait()
	if len(results) != 1 || <-results != "a,1" || w.Check() == nil {
		t.Fatal("expected exactly one collection")
	}
}
