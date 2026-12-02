package proc

import (
	"bytes"
	"path/filepath"
	"slices"
	"strings"
)

const wrapperMax = 8 << 10

type managerDirs struct {
	name, installs, shims string
}

func (f *finder) managerDirs() []managerDirs {
	data := f.envPath("XDG_DATA_HOME", subdir(f.envPath("HOME", ""), ".local", "share"))
	var dirs []managerDirs
	for _, name := range []string{"mise", "rtx"} {
		prefix := strings.ToUpper(name) + "_"
		root := f.envPath(prefix+"DATA_DIR", subdir(data, name))
		installs := f.envPath(prefix+"INSTALLS_DIR", subdir(root, "installs"))
		shims := f.envPath(prefix+"SHIMS_DIR", subdir(root, "shims"))
		dirs = append(dirs, managerDirs{name, installs, shims})
	}
	return dirs
}

func (m managerDirs) toolBins(tool, selector string) []string {
	return versionBins(subdir(m.installs, tool), "bin", selector)
}

type managerWrapper struct {
	manager, tool, selector string
}

func Unwrap(name, path string) string { return host.unwrap(name, path) }

func (f *finder) unwrap(name, path string) string {
	if resolved := f.resolveWrapper(name, path, true); resolved != "" {
		return resolved
	}
	return path
}

func (f *finder) resolveWrapper(name, path string, explicit bool) string {
	if !toolName.MatchString(name) || !filepath.IsAbs(path) {
		return ""
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil || executable(real) == nil {
		return ""
	}
	var wrapper managerWrapper
	var wrapped bool
	if filepath.Base(path) == name || filepath.Base(real) == name {
		wrapper, wrapped = parseMiseWrapper(readSmall(real, wrapperMax), name)
	}
	for _, manager := range f.managerDirs() {
		shim := filepath.Dir(path) == manager.shims && filepath.Base(real) == manager.name
		if !shim && (!wrapped || manager.name != wrapper.manager) {
			continue
		}
		tools := []string{wrapper.tool}
		if wrapper.tool == "" {
			tools = []string{name, "node"}
		}
		if npm, ok := strings.CutPrefix(wrapper.tool, "npm:"); ok && packageOwns(name, npm) {
			tools = []string{strings.NewReplacer("@", "", "/", "-").Replace(wrapper.tool), name}
			tools[0] = strings.ReplaceAll(tools[0], ":", "-")
		}
		for _, tool := range tools {
			if !toolName.MatchString(tool) {
				continue
			}
			selector := strings.TrimPrefix(wrapper.selector, "v")
			if selector == "latest" {
				selector = ""
			}
			for _, dir := range manager.toolBins(tool, selector) {
				candidate := filepath.Join(dir, name)
				if identity, ok := inspectTool(name, candidate, explicit); ok && identity.real != real {
					if _, nested := parseMiseWrapper(readSmall(identity.real, wrapperMax), name); !nested {
						return candidate
					}
				}
			}
		}
		return ""
	}
	return path
}

func parseMiseWrapper(source []byte, name string) (managerWrapper, bool) {
	if !shellScript(source) {
		return managerWrapper{}, false
	}
	for _, line := range strings.Split(string(source), "\n") {
		words := shellWords(line)
		if len(words) > 0 && words[0] == "exec" {
			words = words[1:]
		}
		if len(words) < 4 || (words[1] != "x" && words[1] != "exec") {
			continue
		}
		manager := filepath.Base(words[0])
		if manager != "mise" && manager != "rtx" {
			continue
		}
		dash := slices.Index(words, "--")
		if dash < 2 || dash+1 >= len(words) || words[dash+1] != name {
			continue
		}
		wrapper := managerWrapper{manager: manager}
		for _, word := range words[2:dash] {
			if word == "-q" || word == "--quiet" {
				continue
			}
			if wrapper.tool != "" {
				wrapper.tool = "?"
				break
			}
			wrapper.tool = word
			if i := strings.LastIndexByte(word, '@'); i > 0 && word[i-1] != ':' {
				wrapper.tool, wrapper.selector = word[:i], word[i+1:]
			}
		}
		return wrapper, true
	}
	return managerWrapper{}, false
}

func shellScript(source []byte) bool {
	return bytes.HasPrefix(source, []byte("#!")) && bytes.IndexByte(source, 0) < 0
}

func shellWords(line string) []string {
	var words []string
	var word strings.Builder
	inWord := false
	var quote byte
	for i := 0; i < len(line); i++ {
		ch := line[i]
		switch {
		case quote != 0:
			if ch == quote {
				quote = 0
			} else {
				word.WriteByte(ch)
			}
		case ch == '"' || ch == '\'':
			quote, inWord = ch, true
		case ch == '#' && !inWord:
			i = len(line)
		case ch == ' ' || ch == '\t' || ch == '\r':
			if inWord {
				words = append(words, word.String())
				word.Reset()
				inWord = false
			}
		default:
			word.WriteByte(ch)
			inWord = true
		}
	}
	if quote != 0 {
		return nil
	}
	if inWord {
		words = append(words, word.String())
	}
	return words
}
