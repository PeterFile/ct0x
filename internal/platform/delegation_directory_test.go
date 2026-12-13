package platform_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/store"
)

func TestDelegatedWorkspaceDirectoryReadsOnlyBoundSubtree(t *testing.T) {
	f := collaborationSetupWithWait(t, true, "", 45*time.Second)
	owner := f.next(t)
	if owner.identity.MemberID != f.owner.ID || owner.identity.AttemptID == "" {
		t.Fatalf("expected owner attempt, got %+v", owner.identity)
	}
	task, err := f.s.Task(f.ctx, owner.identity.Scope, f.task.ID)
	if err != nil || task.Mandate == nil || len(task.Mandate.GrantIDs) != 1 {
		t.Fatalf("task directory mandate = %+v, %v", task.Mandate, err)
	}
	var source domain.WorkspaceGrant
	if err := f.db.View(f.ctx, func(r domain.Reader) error {
		var err error
		source, err = r.Grant(owner.identity.Scope, task.Mandate.GrantIDs[0])
		return err
	}); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(source.ResolvedRoot, "allowed")
	sibling := filepath.Join(source.ResolvedRoot, "sibling")
	credential := filepath.Join(source.ResolvedRoot, "SyntheticLogin")
	for _, dir := range []string{root, sibling, credential, filepath.Join(credential, "profile")} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range []struct{ path, content string }{
		{filepath.Join(root, "sample.txt"), "abcdefgh"},
		{filepath.Join(root, "second.txt"), "second"},
		{filepath.Join(sibling, "secret.txt"), "private sibling"},
		{filepath.Join(credential, "auth.json"), "synthetic login"},
	} {
		if err := os.WriteFile(file.path, []byte(file.content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PI_CODING_AGENT_DIR", credential)
	if err := os.Symlink(filepath.Join(sibling, "secret.txt"), filepath.Join(root, "z-link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(root, filepath.Join(source.ResolvedRoot, "directory-alias")); err != nil {
		t.Fatal(err)
	}
	other, err := f.s.SaveGrant(f.ctx, owner.identity.Scope, "", domain.GrantInput{
		MemberID: f.child.ID, Scope: domain.ReadOnly, Root: t.TempDir(),
	}, key("outside delegated mandate"))
	if err != nil {
		t.Fatal(err)
	}
	request := func(k string, sourceID domain.ID, path string) domain.ToolDelegateInput {
		return domain.ToolDelegateInput{ToolWrite: domain.ToolWrite{IdempotencyKey: k}, TaskID: f.task.ID,
			DelegationInput: domain.DelegationInput{DelegateMemberID: f.child.ID, Question: "核对样本",
				DirectoryRead: &domain.DelegationDirectoryInput{GrantID: sourceID, Path: path}}}
	}
	for _, in := range []domain.ToolDelegateInput{
		request("cross-grant", other.ID, "."),
		request("escape", source.ID, "../"),
		request("symlink", source.ID, "directory-alias"),
	} {
		_, err := policyMCP[domain.WorkDelegation](t, f.server, owner.request.MCPToken, domain.ToolDelegateWork, in)
		if !errors.Is(err, domain.Forbidden) && !errors.Is(err, domain.PreconditionFailed) {
			t.Fatalf("out-of-scope delegation %q = %v", in.IdempotencyKey, err)
		}
	}
	credentialPaths := []string{".", "SyntheticLogin", "SyntheticLogin/profile"}
	if _, err := os.Stat(filepath.Join(source.ResolvedRoot, "syntheticlogin")); err == nil {
		credentialPaths = append(credentialPaths, "syntheticlogin", "syntheticlogin/profile")
		t.Log("verified credential aliases on a case-insensitive volume")
	} else if !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	for _, path := range credentialPaths {
		_, err := policyMCP[domain.WorkDelegation](t, f.server, owner.request.MCPToken, domain.ToolDelegateWork,
			request("credential-overlap-"+path, source.ID, path))
		if !errors.Is(err, domain.Forbidden) {
			t.Fatalf("overlapping credential delegation %q = %v", path, err)
		}
	}
	fakeWrite := strings.Replace(delegationBody(t, request("forge-write", source.ID, "allowed")),
		`"path":"allowed"`, `"path":"allowed","scope":"read_write"`, 1)
	if result := f.tool(owner, domain.MemberMCPPath, "delegate_work", fakeWrite); !strings.Contains(result.Body.String(), `"code":-32602`) {
		t.Fatalf("a write scope was accepted in readonly delegation: %s", result.Body.String())
	}
	issued, err := policyMCP[domain.WorkDelegation](t, f.server, owner.request.MCPToken, domain.ToolDelegateWork,
		request("delegate-bound-read", source.ID, "allowed"))
	if err != nil || issued.ID == "" || issued.DirectoryRead == nil || issued.DirectoryRead.GrantID != source.ID {
		t.Fatalf("issued directory delegation = %+v, %v", issued, err)
	}
	reopened, err := store.Open(f.databasePath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	if err := reopened.View(f.ctx, func(r domain.Reader) error {
		stored, err := r.Delegation(owner.identity.Scope, issued.ID)
		if err != nil {
			return err
		}
		if stored.DirectoryRead == nil || stored.DirectoryRead.ParentRoot != source.ResolvedRoot ||
			stored.DirectoryRead.ParentKey != source.ResourceKey || stored.DirectoryRead.RootKey == "" ||
			stored.DirectoryRead.RootKey == source.ResourceKey {
			t.Fatalf("directory fence was not persisted: %+v", stored.DirectoryRead)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	child := f.next(t)
	if child.identity.MemberID != f.child.ID || child.identity.AttemptID != "" ||
		!strings.Contains(child.request.Prompt, `"read_grant_id":"`+string(issued.ID)+`"`) ||
		strings.Contains(child.request.Prompt, source.ResolvedRoot) {
		t.Fatalf("child prompt did not get only a scoped selection: %+v %s", child.identity, child.request.Prompt)
	}
	read := func(in domain.ToolReadWorkspaceFileInput) (domain.ToolReadWorkspaceFileResult, error) {
		return policyMCP[domain.ToolReadWorkspaceFileResult](t, f.server, child.request.MCPToken, domain.ToolReadWorkspaceFile, in)
	}
	list := func(in domain.ToolListWorkspaceDirectoryInput) (domain.ToolListWorkspaceDirectoryResult, error) {
		return policyMCP[domain.ToolListWorkspaceDirectoryResult](t, f.server, child.request.MCPToken, domain.ToolListWorkspaceDirectory, in)
	}
	in := domain.ToolReadWorkspaceFileInput{ReadGrantID: issued.ID, Path: "sample.txt", Length: 4}
	first, err := read(in)
	if err != nil || first.Text == nil || *first.Text != "abcd" || first.NextOffset == nil || first.Revision == "" {
		t.Fatalf("first chunk = %+v, %v", first, err)
	}
	in.Offset, in.Revision = first.NextOffset, first.Revision
	if got, err := read(in); err != nil || got.Text == nil || *got.Text != "efgh" || got.NextOffset != nil {
		t.Fatalf("delegated continuation = %+v, %v", got, err)
	}
	l := domain.ToolListWorkspaceDirectoryInput{ReadGrantID: issued.ID, Limit: 1}
	page, err := list(l)
	if err != nil || len(page.Items) != 1 || page.Items[0].Name != "sample.txt" || page.NextAfter != "sample.txt" {
		t.Fatalf("first directory page = %+v, %v", page, err)
	}
	l.After, l.Revision = page.NextAfter, page.Revision
	if got, err := list(l); err != nil || len(got.Items) != 1 || got.Items[0].Name != "second.txt" {
		t.Fatalf("delegated directory continuation = %+v, %v", got, err)
	}
	if got, err := read(domain.ToolReadWorkspaceFileInput{ReadGrantID: source.ID, Path: "sibling/secret.txt"}); !errors.Is(err, domain.Forbidden) || got.Text != nil {
		t.Fatalf("child reused owner's broader grant: %+v %v", got, err)
	}
	if got, err := read(domain.ToolReadWorkspaceFileInput{ReadGrantID: issued.ID, Path: "z-link"}); !errors.Is(err, domain.Forbidden) || got.Text != nil {
		t.Fatalf("child traversed an outside link: %+v %v", got, err)
	}
	if result := f.tool(child, domain.MemberMCPPath, "read_workspace_file",
		delegationBody(t, domain.ToolReadWorkspaceFileInput{ReadGrantID: issued.ID, Path: "../sibling/secret.txt"})); !strings.Contains(result.Body.String(), `"code":-32602`) {
		t.Fatalf("child escaped delegated root: %s", result.Body.String())
	}
	content := "unexpected write"
	_, err = policyMCP[domain.ToolWriteWorkspaceFileResult](t, f.server, child.request.MCPToken, domain.ToolWriteWorkspaceFile,
		domain.ToolWriteWorkspaceFileInput{ToolWrite: domain.ToolWrite{IdempotencyKey: "attempt-delegated-write"},
			Content: content, WriteGrantID: issued.ID, Path: "new.txt"})
	if !errors.Is(err, domain.Forbidden) {
		t.Fatalf("readonly delegation write = %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "new.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("denied delegated write changed disk: %v", err)
	}

	t.Setenv("PI_CODING_AGENT_DIR", root)
	if got, err := read(in); !errors.Is(err, domain.Forbidden) || got.Text != nil || got.Base64 != nil {
		t.Fatalf("new credential overlap exposed bytes: %+v %v", got, err)
	}
	if got, err := list(l); !errors.Is(err, domain.Forbidden) || len(got.Items) != 0 {
		t.Fatalf("new credential overlap exposed directory items: %+v %v", got, err)
	}
	t.Setenv("PI_CODING_AGENT_DIR", credential)

	replaced := filepath.Join(source.ResolvedRoot, "former-directory")
	if err := os.Rename(root, replaced); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "sample.txt"), []byte("replacement"), 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := read(in); !errors.Is(err, domain.PreconditionFailed) || got.Text != nil || got.Base64 != nil {
		t.Fatalf("replaced delegated root exposed bytes: %+v %v", got, err)
	}
	if err := os.Rename(root, filepath.Join(source.ResolvedRoot, "wrong-directory")); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(replaced, root); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.RevokeGrant(f.ctx, owner.identity.Scope, source.ID, key("revoke parent directory")); err != nil {
		t.Fatal(err)
	}
	if got, err := read(in); err == nil || got.Text != nil || got.Base64 != nil {
		t.Fatalf("revoked delegated continuation exposed bytes: %+v %v", got, err)
	}
	if got, err := list(l); err == nil || len(got.Items) != 0 {
		t.Fatalf("revoked delegated continuation exposed directory items: %+v %v", got, err)
	}
}
