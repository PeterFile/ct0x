package skills

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"agentworkspace/internal/domain"
)

func TestSkillImportRejectsUntrustedPaths(t *testing.T) {
	data, secret := t.TempDir(), t.TempDir()
	put(t, secret, "SKILL.md", skill("review", "outside"))
	for _, test := range []struct {
		name  string
		setup func(string, string) error
	}{
		{"file symlink", os.Symlink},
		{"hard link", os.Link},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			put(t, root, "SKILL.md", skill("review", "正文"))
			if err := test.setup(filepath.Join(secret, "SKILL.md"), filepath.Join(root, "secret")); err != nil {
				t.Fatal(err)
			}
			result, err := Preview(t.Context(), domain.SkillImportSource{Kind: domain.LocalSkillImport, Location: root}, data, nil)
			if !errors.Is(err, ErrInvalid) || len(result.Items) != 0 {
				t.Fatalf("引入了越界文件 %+v %v", result, err)
			}
		})
	}
	parent := t.TempDir()
	if err := os.Symlink(secret, filepath.Join(parent, "link")); err != nil {
		t.Fatal(err)
	}
	for _, source := range []domain.SkillImportSource{
		{Kind: domain.LocalSkillImport, Location: data},
		{Kind: domain.LocalSkillImport, Location: filepath.Join(parent, "link")},
		{Kind: domain.LocalSkillImport, Location: parent, Subdir: "link"},
		{Kind: domain.LocalSkillImport, Location: parent, Subdir: "../outside"},
		{Kind: domain.LocalSkillImport, Location: parent, Subdir: secret},
		{Kind: domain.LocalSkillImport, Location: secret, Ref: "HEAD"},
		{Kind: domain.GitSkillImport, Location: "file://" + secret},
		{Kind: domain.GitSkillImport, Location: "http://example.com/repo"},
		{Kind: domain.GitSkillImport, Location: "https://127.0.0.1/repo"},
		{Kind: domain.GitSkillImport, Location: "https://example.com/repo?x=private"},
		{Kind: domain.GitSkillImport, Location: "https://name@example.com/repo"},
		{Kind: domain.GitSkillImport, Location: "https://example.com:8443/repo"},
		{Kind: domain.GitSkillImport, Location: "https://example.com/repo", Ref: "--help"},
		{Kind: domain.GitSkillImport, Location: "ext::example"},
	} {
		_, err := Preview(t.Context(), source, data, roundTripFunc(func(r *http.Request) (*http.Response, error) {
			t.Error("非法来源触发了网络请求")
			return nil, context.Canceled
		}))
		if !errors.Is(err, ErrInvalid) || strings.Contains(err.Error(), "private") {
			t.Fatalf("无效来源没有被拒绝或错误泄漏参数 %v", err)
		}
	}
	root := filepath.Join(parent, "folder", "review")
	put(t, root, "SKILL.md", skill("review", "已选择"))
	before := domain.SkillImportSource{Kind: domain.LocalSkillImport, Location: root}
	if _, err := Preview(t.Context(), before, data, nil); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Dir(root), filepath.Join(parent, "old")); err != nil {
		t.Fatal(err)
	}
	put(t, secret, "review/SKILL.md", skill("review", "越界正文"))
	if err := os.Symlink(secret, filepath.Dir(root)); err != nil {
		t.Fatal(err)
	}
	if _, err := Preview(t.Context(), before, data, nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("跟随被替换的父目录 %v", err)
	}
}

func TestSkillImportBoundariesAndRawBytes(t *testing.T) {
	data, root := t.TempDir(), t.TempDir()
	put(t, root, "SKILL.md", skill("verify", "只读"))
	put(t, root, "assets/icon", string([]byte{0, 255, 1}))
	marker := filepath.Join(data, "ran")
	script := "#!/bin/sh\ntouch " + marker + "\n"
	put(t, root, "scripts/install.sh", script)
	if err := os.Chmod(filepath.Join(root, "scripts", "install.sh"), 0700); err != nil {
		t.Fatal(err)
	}
	source := domain.SkillImportSource{Kind: domain.LocalSkillImport, Location: root}
	preview, err := Preview(t.Context(), source, data, nil)
	if err != nil || len(preview.Items) != 1 {
		t.Fatalf("获取包含附属资源的快照失败 %v", err)
	}
	for name, want := range map[string]string{"assets/icon": string([]byte{0, 255, 1}), "scripts/install.sh": script} {
		got, err := preview.Items[0].Snapshot.ReadResource(name)
		if err != nil || string(got) != want {
			t.Fatalf("未保留 %q 的原始字节 %v", name, err)
		}
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("导入期间执行了脚本")
	}
	put(t, root, "large", strings.Repeat("x", int(DefaultLimits().MaxFileBytes)+1))
	if _, err := Preview(t.Context(), source, data, nil); !errors.Is(err, ErrLimit) {
		t.Fatalf("未限制文件大小 %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Preview(ctx, source, data, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("未响应取消 %v", err)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return fn(req) }

func TestSkillImportGitBridgeRequiresToken(t *testing.T) {
	calls := 0
	const info = "/info/refs?service=git-upload-pack"
	const base = "https://example.org/team/skills.git"
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	handler := gitStage{ctx: ctx}.fetchHandler("/nonce", base, roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.String() != base+info || len(r.Header.Values("Authorization")) != 0 {
			t.Fatalf("额外请求或凭据转发 %s", r.URL)
		}
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/x-git-upload-pack-advertisement"}}, Body: io.NopCloser(strings.NewReader("refs"))}, nil
	}), cancel)
	for _, prefix := range []string{"", "/wrong", "/nonce-other"} {
		for method, part := range map[string]string{"GET": info, "POST": "/git-upload-pack"} {
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, httptest.NewRequest(method, prefix+part, nil))
			if w.Code != 403 || calls != 0 {
				t.Fatalf("错误前缀能够访问 Git %q %d", prefix, w.Code)
			}
		}
	}
	w := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/nonce"+info, nil)
	req.Header.Set("Authorization", "Bearer fixture")
	handler.ServeHTTP(w, req)
	if w.Code != 200 || calls != 1 || w.Body.String() != "refs" {
		t.Fatalf("正确前缀无法读取 %d", w.Code)
	}
}

func gitFixture(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", append([]string{"-c", "core.hooksPath=/dev/null", "-c", "user.name=fixture", "-c", "user.email=fixture@example.com"}, args...)...)
	cmd.Dir = dir
	cmd.Env = []string{"HOME=" + dir, "PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null"}
	data, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s %v %s", args[0], err, data)
	}
	return strings.TrimSpace(string(data))
}

func TestSkillImportSmartHTTPS(t *testing.T) {
	root, data := t.TempDir(), t.TempDir()
	gitFixture(t, root, "init", "--quiet", "--template=")
	put(t, root, "bundle/review/SKILL.md", skill("review", "读取原文"))
	put(t, root, "bundle/review/resources/file", "固定资源")
	gitFixture(t, root, "add", ".")
	gitFixture(t, root, "commit", "-qm", "fixture")
	commit := gitFixture(t, root, "rev-parse", "HEAD")
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		args := []string{"upload-pack", "--stateless-rpc"}
		switch {
		case r.Method == "GET" && r.RequestURI == "/team/skills.git/info/refs?service=git-upload-pack":
			args = append(args, "--advertise-refs")
			w.Header().Set("Content-Type", "application/x-git-upload-pack-advertisement")
			_, _ = io.WriteString(w, "001e# service=git-upload-pack\n0000")
		case r.Method == "POST" && r.RequestURI == "/team/skills.git/git-upload-pack":
			w.Header().Set("Content-Type", "application/x-git-upload-pack-result")
		default:
			t.Errorf("意外的 Git 请求 %s %s", r.Method, r.RequestURI)
			w.WriteHeader(400)
			return
		}
		cmd := exec.CommandContext(r.Context(), "git", append(args, root)...)
		cmd.Stdin, cmd.Stdout = r.Body, w
		if err := cmd.Run(); err != nil {
			t.Errorf("Git 服务返回错误 %v", err)
		}
	}))
	defer server.Close()
	local, _ := url.Parse(server.URL)
	transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Scheme != "https" || r.URL.Host != "git.example.org" {
			t.Errorf("Git 访问了错误的目标 %s", r.URL)
		}
		clone := r.Clone(r.Context())
		clone.URL.Host = local.Host
		return server.Client().Transport.RoundTrip(clone)
	})
	source := domain.SkillImportSource{Kind: domain.GitSkillImport, Location: "https://git.example.org/team/skills.git", Subdir: "bundle"}
	preview, err := Preview(t.Context(), source, data, transport)
	if err != nil || preview.Commit != commit || len(preview.Items) != 1 {
		t.Fatalf("HTTPS 导入失败 %+v %v", preview, err)
	}
	got, err := preview.Items[0].Snapshot.ReadResource("resources/file")
	if err != nil || string(got) != "固定资源" {
		t.Fatalf("HTTPS 读取资源失败 %q %v", got, err)
	}
}

func TestSkillImportGitDoesNotRunRepositoryConfiguration(t *testing.T) {
	root, data := t.TempDir(), t.TempDir()
	gitFixture(t, root, "init", "--quiet", "--template=")
	put(t, root, "SKILL.md", skill("inspect", "只读"))
	put(t, root, ".gitattributes", "references/* filter=custom\n")
	put(t, root, "references/example", "原始字节")
	gitFixture(t, root, "add", ".")
	gitFixture(t, root, "commit", "-qm", "first")
	marker := filepath.Join(data, "executed")
	executable := filepath.Join(root, "git")
	put(t, root, "git", "#!/bin/sh\ntouch '"+marker+"'\n")
	if err := os.Chmod(executable, 0700); err != nil {
		t.Fatal(err)
	}
	gitFixture(t, root, "config", "filter.custom.smudge", executable)
	gitFixture(t, root, "config", "core.fsmonitor", executable)
	t.Setenv("PATH", root+":"+os.Getenv("PATH"))
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(root, ".git", "config"))
	source := domain.SkillImportSource{Kind: domain.GitSkillImport, Location: root}
	preview, err := Preview(t.Context(), source, data, nil)
	if err != nil || len(preview.Items) != 1 {
		t.Fatalf("读取 Git 快照失败 %v", err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("导入执行了仓库里的命令")
	}
	got, err := preview.Items[0].Snapshot.ReadResource("references/example")
	if err != nil || string(got) != "原始字节" {
		t.Fatalf("Git 资源已被过滤 %q %v", got, err)
	}
}

func TestSkillImportRejectsExternalGitObjectsAndLinks(t *testing.T) {
	outside, root, data := t.TempDir(), t.TempDir(), t.TempDir()
	gitFixture(t, outside, "init", "--quiet", "--template=")
	put(t, outside, "SKILL.md", skill("outside", "其他仓库"))
	gitFixture(t, outside, "add", ".")
	gitFixture(t, outside, "commit", "-qm", "outside")
	commit := gitFixture(t, outside, "rev-parse", "HEAD")
	gitFixture(t, root, "init", "--quiet", "--template=")
	put(t, root, ".git/objects/info/alternates", filepath.Join(outside, ".git", "objects")+"\n")
	put(t, root, ".git/HEAD", commit+"\n")
	source := domain.SkillImportSource{Kind: domain.GitSkillImport, Location: root}
	if result, err := Preview(t.Context(), source, data, nil); err == nil || len(result.Items) > 0 {
		t.Fatalf("读取了外部 Git 对象 %v", err)
	}
	if err := os.Symlink(filepath.Join(root, ".git", "HEAD"), filepath.Join(outside, "link")); err != nil {
		t.Fatal(err)
	}
	gitFixture(t, outside, "add", "link")
	gitFixture(t, outside, "commit", "-qm", "link")
	source.Location = outside
	if result, err := Preview(t.Context(), source, data, nil); !errors.Is(err, ErrInvalid) || len(result.Items) > 0 {
		t.Fatalf("导入包含链接的 Git 快照 %v", err)
	}
}

func TestSkillImportPublicNetworkDenial(t *testing.T) {
	source := domain.SkillImportSource{Kind: domain.GitSkillImport, Location: "https://example.org/team/skills.git"}
	denied := roundTripFunc(func(*http.Request) (*http.Response, error) { return nil, domain.Forbidden })
	result, err := Preview(t.Context(), source, t.TempDir(), denied)
	if !errors.Is(err, domain.Forbidden) || len(result.Items) > 0 {
		t.Fatalf("公网策略拒绝没有反馈给调用方 %v", err)
	}
}
