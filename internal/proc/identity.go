package proc

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
)

var npmOwners = map[string][]string{
	"pi":       {"@earendil-works/pi-coding-agent", "@mariozechner/pi-coding-agent"},
	"codex":    {"@openai/codex"},
	"claude":   {"@anthropic-ai/claude-code"},
	"opencode": {"opencode-ai", "@opencode/cli", "@opencode-ai/cli"},
	"gemini":   {"@google/gemini-cli"},
	"copilot":  {"@github/copilot"},
}

var (
	nativeCodexName = regexp.MustCompile(`^codex-(?:aarch64|x86_64)-(?:apple-darwin|unknown-linux-(?:gnu|musl))$`)
	platformPackage = regexp.MustCompile(`^(darwin|linux)-(?:arm64|x64)(?:-baseline)?(?:-musl)?$`)
)

func packageOwns(tool, pkg string) bool {
	owners, known := npmOwners[tool]
	if !known {
		return filepath.Base(pkg) == tool
	}
	if slices.Contains(owners, pkg) {
		return true
	}
	for _, owner := range owners {
		if osArch, ok := strings.CutPrefix(pkg, owner+"-"); ok && platformPackage.MatchString(osArch) {
			return true
		}
	}
	if tool == "opencode" {
		osArch, ok := strings.CutPrefix(pkg, "opencode-")
		return ok && platformPackage.MatchString(osArch)
	}
	return false
}

type toolIdentity struct {
	real, manifest, shimTarget string
	info                       os.FileInfo
	version                    string
}

func BinsOwn(name, path string) bool {
	_, ok := inspectTool(name, host.resolveWrapper(name, path))
	return ok
}

func ExecutableMetadata(name, path string) (string, []string) {
	id, owned := inspectTool(name, host.resolveWrapper(name, path))
	if !owned {
		return "", nil
	}
	files := []string{id.real}
	if id.manifest != "" {
		files = append(files, id.manifest)
	}
	if id.shimTarget != "" {
		files = append(files, id.shimTarget)
	}
	return id.version, files
}

func inspectTool(name, path string) (toolIdentity, bool) {
	if !filepath.IsAbs(path) || !toolName.MatchString(name) {
		return toolIdentity{}, false
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return toolIdentity{}, false
	}
	info := executable(real)
	if info == nil {
		return toolIdentity{}, false
	}
	id := toolIdentity{real: real, info: info}
	if root, pkg := npmPackage(real); root != "" {
		version, owns := ownedPackageVersion(name, real, root, pkg)
		id.version, id.manifest = version, filepath.Join(root, "package.json")
		return id, owns
	}
	if id.version = versionFromLayout(name, real); id.version != "" {
		return id, true
	}
	base := filepath.Base(real)
	if base != name && (name != "codex" || !nativeCodexName.MatchString(base)) {
		return toolIdentity{}, false
	}
	source := readSmall(real, wrapperMax)
	if target := npmShimTarget(real, source); target != "" {
		id.shimTarget = target
		target, err = filepath.EvalSymlinks(target)
		if err != nil {
			return toolIdentity{}, false
		}
		if st, err := os.Stat(target); err != nil || !st.Mode().IsRegular() {
			return toolIdentity{}, false
		}
		root, pkg := npmPackage(target)
		version, owns := ownedPackageVersion(name, target, root, pkg)
		id.version, id.manifest = version, filepath.Join(root, "package.json")
		return id, owns
	}
	return id, !foreignLauncher(name, source) && (name != "copilot" || !editorLauncher(real))
}

func npmPackage(path string) (root, pkg string) {
	for dir := filepath.Dir(path); dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
		parent := filepath.Dir(dir)
		if filepath.Base(parent) == "node_modules" {
			return dir, filepath.Base(dir)
		}
		if strings.HasPrefix(filepath.Base(parent), "@") && filepath.Base(filepath.Dir(parent)) == "node_modules" {
			return dir, filepath.Base(parent) + "/" + filepath.Base(dir)
		}
	}
	return "", ""
}

func ownedPackageVersion(name, target, root, pkg string) (string, bool) {
	if root == "" || !packageOwns(name, pkg) {
		return "", false
	}
	var manifest struct {
		Name    string          `json:"name"`
		Version string          `json:"version"`
		Bin     json.RawMessage `json:"bin"`
	}
	data := readSmall(filepath.Join(root, "package.json"), 256<<10)
	if json.Unmarshal(data, &manifest) != nil || manifest.Name != "" && manifest.Name != pkg {
		return "", false
	}
	if len(manifest.Bin) != 0 && string(manifest.Bin) != "null" {
		var bin string
		if json.Unmarshal(manifest.Bin, &bin) != nil {
			var bins map[string]string
			if json.Unmarshal(manifest.Bin, &bins) != nil {
				return "", false
			}
			bin = bins[name]
		}
		if !filepath.IsLocal(bin) {
			return "", false
		}
		if real, err := filepath.EvalSymlinks(filepath.Join(root, bin)); err != nil || real != target {
			return "", false
		}
	}
	return normalizedVersion(manifest.Version), true
}

func npmShimTarget(path string, source []byte) string {
	if !shellScript(source) {
		return ""
	}
	for _, line := range strings.Split(string(source), "\n") {
		words := shellWords(line)
		if len(words) < 3 || words[0] != "exec" || words[len(words)-1] != "$@" {
			continue
		}
		for _, word := range words[1 : len(words)-1] {
			rel, ok := strings.CutPrefix(word, "$basedir/")
			if !ok {
				rel, ok = strings.CutPrefix(word, "${basedir}/")
			}
			rel = strings.TrimPrefix(rel, "./")
			if !ok || strings.ContainsAny(rel, "$`") {
				continue
			}
			for _, prefix := range []string{"node_modules/", "../lib/node_modules/", "../node_modules/"} {
				suffix, ok := strings.CutPrefix(rel, prefix)
				if ok && filepath.IsLocal(suffix) && filepath.Clean(suffix) == suffix {
					return filepath.Join(filepath.Dir(path), rel)
				}
			}
		}
	}
	return ""
}

func foreignLauncher(name string, source []byte) bool {
	if !shellScript(source) {
		return false
	}
	for line := range strings.SplitSeq(string(source), "\n") {
		words := shellWords(line)
		if len(words) >= 2 && words[0] == "exec" {
			other := filepath.Base(words[1])
			if other != name && npmOwners[other] != nil {
				return true
			}
		}
	}
	return false
}

func versionFromLayout(name, path string) string {
	dir := filepath.Dir(path)
	if name == "claude" && filepath.Base(dir) == "versions" && filepath.Base(filepath.Dir(dir)) == "claude" {
		return normalizedVersion(filepath.Base(path))
	}
	if filepath.Base(path) == name && filepath.Base(dir) == "bin" {
		version := filepath.Dir(dir)
		formula := filepath.Dir(version)
		if filepath.Base(formula) == name && filepath.Base(filepath.Dir(formula)) == "Cellar" {
			return normalizedVersion(filepath.Base(version))
		}
	}
	return ""
}

func editorLauncher(path string) bool {
	dir := filepath.Dir(path)
	for range 3 {
		for _, candidate := range []string{filepath.Join(dir, "product.json"), filepath.Join(dir, "resources", "app", "product.json")} {
			if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() {
				return true
			}
		}
		dir = filepath.Dir(dir)
	}
	return false
}

func openRegular(path string) (*os.File, os.FileInfo) {
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, nil
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		file.Close()
		return nil, nil
	}
	return file, info
}

func readSmall(path string, limit int64) []byte {
	file, info := openRegular(path)
	if file == nil {
		return nil
	}
	defer file.Close()
	if info.Size() > limit {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil || int64(len(data)) > limit {
		return nil
	}
	return data
}
