package platform_test

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"agentworkspace/internal/domain"
)

func TestChatComposesWorkspaceWriteLimits(t *testing.T) {
	for _, tc := range []struct {
		name, content string
		operation     domain.PolicyOperation
	}{
		{"juxtaposed", "请修改代码，这次只提交方案。", domain.TextWork},
		{"attached contrast", "请修改代码，但这次只提交方案。", domain.TextWork},
		{"standalone contrast", "请修改代码，但是，这次只提交方案。", domain.TextWork},
		{"inline contrast", "请修改代码但这次只提交方案。", domain.TextWork},
		{"multiple inline contrasts", "请修改代码但是先讨论风险不过本次只提交方案。", domain.TextWork},
		{"different limit", "请修改代码；然而本轮不得更改任何工作区文件。", domain.TextWork},
		{"limit first", "这次只提交方案。请修改代码。", domain.TextWork},
		{"limit first with contrast", "请整理交付内容，不过这次只提交方案，请修改代码。", domain.TextWork},
		{"inline limit first", "请修改代码。这次只提交方案但请修改代码。", domain.TextWork},
		{"multiple inline contrasts limit first", "请修改代码。这次只提交方案不过先核对关键点但请修改代码。", domain.TextWork},
		{"connector in filename", "请修改代码，请帮我不要修改 config/不过.yaml。", domain.TextWork},
		{"contrast before literal filename", "请修改代码，不过请帮我不要修改 config/不过.yaml。", domain.TextWork},
		{"contrast before literal basename", "请修改代码，不过请帮我不要修改 不过.yaml。", domain.TextWork},
		{"contrast before compound basename", "请修改代码，不过请帮我不要修改 导出不过样本.yaml。", domain.TextWork},
		{"multiple contrasts before literal filename", "请修改代码但是先讨论风险不过不要修改 config/导出不过样本.yaml。", domain.TextWork},
		{"read scope retained", "请只读调查工作区，请修改代码，但这次只提交方案。", domain.ReadOnlyInvestigation},
		{"plain write", "请修改代码。", domain.WorkspaceWrite},
		{"affirmative contrast", "请修改代码，但先核对默认值。", domain.WorkspaceWrite},
		{"quoted limit", "请修改代码，但‘这次只提交方案’是旧例。", domain.WorkspaceWrite},
		{"reported limit", "请修改代码，但值班人说，这次只提交方案。", domain.WorkspaceWrite},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, api, grant := directoryAuthorityFixture(t)
			result := libraryResponse[domain.MessageResult](t, libraryRequest(t, api, http.MethodPost, channelAPI(f.scope)+"/messages", "request", "",
				domain.MessageInput{Content: tc.content}), http.StatusCreated)
			if result.Task == nil || result.Decision != nil {
				t.Fatalf("chat did not admit work: task=%t, decision=%t", result.Task != nil, result.Decision != nil)
			}
			path := channelAPI(result.Message.Scope) + "/tasks/" + string(result.Task.ID)
			task := libraryResponse[domain.TaskDetails](t, libraryRequest(t, api, http.MethodGet, path, "", "", nil), http.StatusOK)
			if task.Mandate == nil || task.Mandate.AuthorityKind != domain.PolicyAuthority || task.Mandate.OriginMessageID != result.Message.ID {
				t.Fatal("admitted task did not retain the chat policy mandate")
			}

			wantWrite := tc.operation == domain.WorkspaceWrite
			var wantGrants []domain.ID
			if tc.operation != domain.TextWork {
				wantGrants = []domain.ID{grant.ID}
			}
			if result.Task.WorkspaceWrite != wantWrite || task.WorkspaceWrite != wantWrite || !slices.Equal(task.Mandate.GrantIDs, wantGrants) {
				t.Errorf("chat workspace_write=%t, persisted workspace_write=%t, grant_count=%d, bound_directory=%t, want operation %s",
					result.Task.WorkspaceWrite, task.WorkspaceWrite, len(task.Mandate.GrantIDs), slices.Contains(task.Mandate.GrantIDs, grant.ID), tc.operation)
			}

			run := startOfflineTask(t, f, task.ID)
			const sample = "sample.txt"
			read, readErr := policyMCP[domain.ToolReadArtifactResult](t, api, run.request.MCPToken, domain.ToolReadArtifact,
				domain.ToolReadArtifactInput{ReadGrantID: grant.ID, Path: sample})
			if tc.operation == domain.TextWork {
				if !errors.Is(readErr, domain.Forbidden) || read.Text != nil {
					t.Errorf("text work accessed directory: got content=%t, error=%v", read.Text != nil, readErr)
				}
			} else if readErr != nil || read.Text == nil || *read.Text != investigationSample {
				t.Errorf("directory task could not read original fixture: %v", readErr)
			}

			replacement := "更新后的本地样本"
			_, writeErr := policyMCP[domain.ArtifactVersion](t, api, run.request.MCPToken, domain.ToolPublishArtifact,
				domain.ToolPublishInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "write-sample"},
					PublishInput: domain.PublishInput{Name: sample, Content: &replacement, WriteGrantID: grant.ID, WritePath: sample,
						ExpectedHash: key(investigationSample).PayloadSHA256}})
			bytes, err := os.ReadFile(filepath.Join(grant.Root, sample))
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("want=%s, workspace_write=%t, grant_count=%d, read=%t, write_error=%v, fixture=%q",
				tc.operation, task.WorkspaceWrite, len(task.Mandate.GrantIDs), read.Text != nil, writeErr, bytes)
			if wantWrite {
				if writeErr != nil || string(bytes) != replacement {
					t.Errorf("explicit directory write did not update fixture: %v, %q", writeErr, bytes)
				}
			} else if !errors.Is(writeErr, domain.Forbidden) || string(bytes) != investigationSample {
				t.Errorf("operation %s could write fixture: %v, %q", tc.operation, writeErr, bytes)
			}
		})
	}
}
