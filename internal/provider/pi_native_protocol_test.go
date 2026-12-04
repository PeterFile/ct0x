package provider

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPiNativeProtocolRejectsExtraAuthorityAndMalformedFrames(t *testing.T) {
	for _, frame := range []string{
		`{"op":"read","Op":"write","path":"/work/file"}`,
		`{"op":"read","path":"/work/a","path":"/work/b"}`,
		`{"op":"read","path":"/work/a","grant":"other"}`,
		`{"op":"read","path":"/work/a","token":"untrusted"}`,
		`{"op":"read","path":null}`,
		`{"op":"bash","command":"pwd","cwd":"/work","env":{"PATH":"/untrusted"}}`,
		`{"op":"read","path":"relative"}`,
		`{"op":"read","path":"/work/../other"}`,
		`{"op":"bash","command":"pwd","cwd":"/work","timeoutMs":0}`,
		`{"op":"bash","command":"pwd","cwd":"/work","timeoutMs":2147483648}`,
		`{"op":"read","path":"/work/a"} {}`,
	} {
		var in piNativeInput
		if decodePiNativeObject([]byte(frame), &in, piNativeInputFields) == nil && in.valid() {
			t.Errorf("accepted invalid frame %s", frame)
		}
	}
	var in piNativeInput
	if err := decodePiNativeObject([]byte(`{"op":"write","path":"/work/a","data":""}`), &in, piNativeInputFields); err != nil || !in.valid() {
		t.Fatalf("valid empty write rejected: %v", err)
	}
	if _, err := decodePiNativeData("YQ==\n"); err == nil {
		t.Fatal("accepted noncanonical base64")
	}
}

func TestPiNativeWorkerFilesAndShell(t *testing.T) {
	cwd := t.TempDir()
	path := filepath.Join(cwd, "sub", "notes.txt")
	parent := filepath.Dir(path)
	first := base64.StdEncoding.EncodeToString([]byte("original\n"))
	second := base64.StdEncoding.EncodeToString([]byte("changed\n"))
	cat := "printf 'chunk-one\\n'; printf 'chunk-two\\n' >&2; exit 7"
	t.Setenv("PI_CODING_AGENT_DIR", "synthetic-controller-only")
	t.Setenv("AW_MEMBER_MCP_TOKEN", "synthetic-server-claim")
	t.Setenv("AW_PI_NATIVE_TOKEN_FILE", "synthetic-worker-capability")
	envCheck := "[ -z \"$PI_CODING_AGENT_DIR$AW_MEMBER_MCP_TOKEN$AW_PI_NATIVE_TOKEN_FILE\" ]"
	inputs := []piNativeInput{
		{Op: "mkdir", Path: &parent},
		{Op: "write", Path: &path, Data: &first},
		{Op: "read-access", Path: &path},
		{Op: "edit-access", Path: &path},
		{Op: "read", Path: &path},
		{Op: "write", Path: &path, Data: &second},
		{Op: "bash", Command: &cat, CWD: &cwd},
		{Op: "bash", Command: &envCheck, CWD: &cwd},
	}
	var request, response bytes.Buffer
	encode := json.NewEncoder(&request)
	for i, in := range inputs {
		if err := encode.Encode(piNativeRequest{Version: piNativeVersion, ID: uint64(i + 1), piNativeInput: in}); err != nil {
			t.Fatal(err)
		}
	}
	if err := runPiNativeWorker(&request, &response); err != nil {
		t.Fatal(err)
	}
	read := bufio.NewScanner(&response)
	var tail strings.Builder
	id, seq := uint64(1), uint64(1)
	for read.Scan() {
		var row piNativeEvent
		if err := decodePiNativeObject(read.Bytes(), &row, "v id kind seq data mime exitCode error truncated"); err != nil ||
			row.Error != "" || !row.valid(id, seq, inputs[id-1].Op == "bash") {
			t.Fatalf("invalid event: %+v %v", row, err)
		}
		if row.Kind == "chunk" {
			data, err := decodePiNativeData(row.Data)
			if err != nil {
				t.Fatal(err)
			}
			tail.Write(data)
			seq++
			continue
		}
		switch id {
		case 5:
			if row.Data != first {
				t.Fatal("read did not return original bytes")
			}
		case 7:
			if row.Exit == nil || *row.Exit != 7 {
				t.Fatalf("lost nonzero exit: %+v", row)
			}
		case 8:
			if row.Exit == nil || *row.Exit != 0 {
				t.Fatalf("worker shell got control environment: %+v", row)
			}
		}
		id++
		seq = 1
	}
	if err := read.Err(); err != nil {
		t.Fatal(err)
	}
	if id != uint64(len(inputs)+1) || !strings.Contains(tail.String(), "chunk-one\n") || !strings.Contains(tail.String(), "chunk-two\n") {
		t.Fatalf("missing output or terminal event: id=%d output=%q", id, tail.String())
	}
	changed, err := os.ReadFile(path)
	if err != nil || string(changed) != "changed\n" {
		t.Fatalf("write result: %q, %v", changed, err)
	}
}

func TestPiNativeWorkerStopsOnUnpairedInput(t *testing.T) {
	f := strings.NewReader(`{"v":1,"id":5,"op":"read","path":"/missing"}` + "\n")
	var output bytes.Buffer
	err := runPiNativeWorker(f, &output)
	if !errors.Is(err, errPiNativeProtocol) || output.Len() != 0 {
		t.Fatalf("unpaired input returned %v, %q", err, output.String())
	}
}

func TestPiNativeProtocolWorkerFixture(t *testing.T) {
	if os.Getenv("AW_PI_NATIVE_WORKER_FIXTURE") != "1" {
		return
	}
	if err := runPiNativeWorker(os.Stdin, os.Stdout); err != nil {
		os.Exit(125)
	}
	os.Exit(0)
}
