package routeproposal_test

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"testing"

	"agentworkspace/internal/coordination/routeproposal"
)

type frozenCase struct {
	ID      string `json:"id"`
	Message string `json:"message"`
}

func TestFrozenRoutingFixtures(t *testing.T) {
	for name, want := range map[string]string{
		"testdata/cases.jsonl":          "2a4a8467fe4de101f9c23a8e7ddee6d6daeb2b3bbed44779288d670d2cc70110",
		"testdata/task-candidates.json": "cef53a236181726743f7f83d971e5ba16466ac0f84e9011df66856e0ae074e47",
	} {
		got := fmt.Sprintf("%x", sha256.Sum256(readFile(t, name)))
		if got != want {
			t.Errorf("frozen fixture %s has digest %s, want %s", name, got, want)
		}
	}
}

func TestFrozenRoutingRequests(t *testing.T) {
	cases := make(map[string]string)
	for _, row := range readRows[frozenCase](t, "testdata/cases.jsonl") {
		if row.ID == "" || row.Message == "" || cases[row.ID] != "" {
			t.Fatalf("invalid or duplicate message fixture %q", row.ID)
		}
		cases[row.ID] = row.Message
		request, err := routeproposal.Build(routeproposal.Input{Message: row.Message, Project: routeproposal.Project{Name: "回放"}})
		if err != nil || !json.Valid([]byte(request.Prompt())) {
			t.Fatalf("请求 %s 未生成有效输入 %v", row.ID, err)
		}
	}
	if len(cases) != 30 {
		t.Fatalf("loaded %d frozen cases, want 30", len(cases))
	}
}

func readFile(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func readRows[T any](t *testing.T, name string) []T {
	t.Helper()
	var rows []T
	lines := bufio.NewScanner(bytes.NewReader(readFile(t, name)))
	for lines.Scan() {
		var row T
		if err := json.Unmarshal(lines.Bytes(), &row); err != nil {
			t.Fatal(err)
		}
		rows = append(rows, row)
	}
	if err := lines.Err(); err != nil {
		t.Fatal(err)
	}
	return rows
}
