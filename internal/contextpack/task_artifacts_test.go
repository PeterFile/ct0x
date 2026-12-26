package contextpack

import (
	"encoding/json"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestTaskArtifactMetadataYieldsToPendingUserInput(t *testing.T) {
	in := Input{
		Scope: scope, TaskID: "task", TaskRevision: 1, Responsibility: "处理任务", MaxBytes: 1024,
		Pending: []domain.Message{message(1, "保留本轮原始要求")},
		TaskArtifacts: &domain.TaskArtifactSpace{
			ReadDir: "data/task", WriteDir: "data/task/owner",
			Files: []domain.TaskArtifactFile{{Path: strings.Repeat("资料", 300)}},
		},
	}
	raw, err := Build(in)
	if err != nil {
		t.Fatal(err)
	}
	var got packet
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got.TaskArtifacts == nil || got.TaskArtifacts.ReadDir != in.TaskArtifacts.ReadDir || got.TaskArtifacts.WriteDir != in.TaskArtifacts.WriteDir ||
		len(got.TaskArtifacts.Files) != 0 || len(in.TaskArtifacts.Files) != 1 || len(got.Pending) != 1 || got.Pending[0].Content != in.Pending[0].Content {
		t.Fatalf("task metadata displaced instructions or mutated the request: %s", raw)
	}
}
