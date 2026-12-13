package platform_test

import (
	"bytes"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"agentworkspace/internal/coordination/routeproposal"
	"agentworkspace/internal/domain"
)

func TestWorkspaceMCPChunkedReadAndList(t *testing.T) {
	f, member, grant := readInvestigationFixture(t)
	api := libraryAPI(t, f)
	routed := routeFixtureAPI(f, api, fixtureDirectoryRoute(routeproposal.NewWork, routeproposal.WorkspaceRead, grant))
	start := readInvestigationChat(t, routed, f.scope, "workspace-reader-mcp",
		domain.MessageInput{Content: "请只读调查工作区里的导出样本。"})
	if start.Task == nil || start.Task.WorkspaceWrite || start.Task.AssigneeMemberID != member.ID || start.Decision != nil {
		t.Fatalf("read-only task was not admitted: %+v", start)
	}
	run := startOfflineTask(t, f, start.Task.ID)
	token := run.request.MCPToken
	root := filepath.Join(grant.Root, "assets")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	binary := bytes.Repeat([]byte{0xff, 0, 0x11, 0xfe}, 100_000)
	filename := filepath.Join(root, "large.bin")
	if err := os.WriteFile(filename, binary, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "说明.txt"), []byte("导出报告"), 0600); err != nil {
		t.Fatal(err)
	}
	private := filepath.Join(root, ".workspacefs-staging")
	if err := os.Mkdir(private, 0700); err != nil {
		t.Fatal(err)
	}
	external := filepath.Join(t.TempDir(), "external")
	if err := os.WriteFile(external, []byte("ungranted"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(external, filepath.Join(root, "symlink")); err != nil {
		t.Fatal(err)
	}

	list := domain.ToolListWorkspaceDirectoryInput{ReadGrantID: grant.ID, Path: "assets", Limit: 1}
	for i, want := range []domain.WorkspaceDirectoryEntry{
		{Name: "large.bin", Kind: "file", Size: int64(len(binary))},
		{Name: "symlink", Kind: "symlink", Size: int64(len(external))},
		{Name: "说明.txt", Kind: "file", Size: int64(len("导出报告"))},
	} {
		page, err := policyMCP[domain.ToolListWorkspaceDirectoryResult](t, api, token, domain.ToolListWorkspaceDirectory, list)
		if err != nil || len(page.Items) != 1 || page.Items[0] != want || page.Path != "assets" || page.Revision == "" ||
			(list.Revision != "" && page.Revision != list.Revision) {
			t.Fatalf("directory page %d = %+v, %v", i, page, err)
		}
		next := want.Name
		if i == 2 {
			next = ""
		}
		if page.NextAfter != next {
			t.Fatalf("directory page %d continuation = %q, want %q", i, page.NextAfter, next)
		}
		list.After, list.Revision = page.NextAfter, page.Revision
	}
	list.After = "large.bin"
	if err := os.WriteFile(filepath.Join(root, "another"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if page, err := policyMCP[domain.ToolListWorkspaceDirectoryResult](t, api, token, domain.ToolListWorkspaceDirectory, list); !errors.Is(err, domain.Conflict) || len(page.Items) != 0 {
		t.Fatalf("stale directory page = %+v, %v", page, err)
	}

	read := domain.ToolReadWorkspaceFileInput{ReadGrantID: grant.ID, Path: "assets/large.bin", Length: 120_000}
	var all []byte
	for {
		result, err := policyMCP[domain.ToolReadWorkspaceFileResult](t, api, token, domain.ToolReadWorkspaceFile, read)
		if err != nil || result.Base64 == nil || result.Text != nil || result.ChunkEncoding != "base64" ||
			result.FileSize != int64(len(binary)) || result.Revision == "" ||
			(read.Revision != "" && read.Revision != result.Revision) {
			t.Fatalf("missing binary chunk at %d: %v", len(all), err)
		}
		chunk, err := base64.StdEncoding.DecodeString(*result.Base64)
		if err != nil || result.ChunkSHA256 != key(string(chunk)).PayloadSHA256 {
			t.Fatalf("invalid encoded chunk: %v", err)
		}
		all = append(all, chunk...)
		read.Revision = result.Revision
		if result.NextOffset == nil {
			break
		}
		if *result.NextOffset != int64(len(all)) || len(all) >= len(binary) {
			t.Fatalf("unexpected continuation %d after %d bytes", *result.NextOffset, len(all))
		}
		read.Offset = result.NextOffset
	}
	if !bytes.Equal(all, binary) {
		t.Fatal("chunked MCP reads did not reconstruct the original bytes")
	}
	binary[0] = 0
	if err := os.WriteFile(filename, binary, 0600); err != nil {
		t.Fatal(err)
	}
	if stale, err := policyMCP[domain.ToolReadWorkspaceFileResult](t, api, token, domain.ToolReadWorkspaceFile, read); !errors.Is(err, domain.Conflict) || stale.Base64 != nil {
		t.Fatalf("stale file continuation returned bytes: %v", err)
	}
	read = domain.ToolReadWorkspaceFileInput{ReadGrantID: grant.ID, Path: "assets/symlink"}
	if denied, err := policyMCP[domain.ToolReadWorkspaceFileResult](t, api, token, domain.ToolReadWorkspaceFile, read); !errors.Is(err, domain.Forbidden) || denied.Text != nil {
		t.Fatalf("MCP could follow symlink outside its grant: %v", err)
	}
	forged := domain.ToolListWorkspaceDirectoryInput{ReadGrantID: "unauthorized", Path: "assets"}
	if denied, err := policyMCP[domain.ToolListWorkspaceDirectoryResult](t, api, token, domain.ToolListWorkspaceDirectory, forged); !errors.Is(err, domain.Forbidden) || len(denied.Items) != 0 {
		t.Fatalf("ungranted directory returned entries: %v", err)
	}
}
