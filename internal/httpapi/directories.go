package httpapi

import (
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"agentworkspace/internal/domain"
	"golang.org/x/sys/unix"
)

const (
	directoriesPath  = "/api/v1/fs/directories"
	maxDirectoryPath = 2048
	maxDirectories   = 200
	maxDirectoryScan = 1024
)

var systemDirectories = []string{
	"/applications", "/bin", "/boot", "/cores", "/dev", "/etc", "/lib", "/lib32", "/lib64", "/library",
	"/private/etc", "/private/var", "/proc", "/root", "/run", "/sbin", "/sys", "/system", "/usr", "/var",
}

type directoryItem struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

type directoryPage struct {
	NodeID     domain.ExecutionNodeID `json:"node_id"`
	Path       string                 `json:"path"`
	ParentPath string                 `json:"parent_path,omitempty"`
	Selectable bool                   `json:"selectable"`
	Items      []directoryItem        `json:"items"`
	Truncated  bool                   `json:"truncated"`
}

type directoryBrowser struct {
	node           domain.ExecutionNodeID
	home           string
	protectedRoots []string
}

type driverSpecSource interface {
	DriverSpecs() ([]domain.DriverSpec, bool)
}

func directoryRoute(dataDir string, node domain.ExecutionNodeID, specs []domain.DriverSpec) Route {
	home, _ := os.UserHomeDir()
	config, _ := os.UserConfigDir()
	browser := directoryBrowser{node: node, home: resolveDirectorySetting(home), protectedRoots: append([]string{}, systemDirectories...)}
	paths := []string{dataDir, config}
	for _, spec := range specs {
		for _, name := range spec.ProtectedHomeEnvVars {
			paths = append(paths, os.Getenv(name))
		}
	}
	for _, path := range paths {
		if root := resolveDirectorySetting(path); root != "" {
			browser.protectedRoots = append(browser.protectedRoots, strings.ToLower(root))
		}
	}
	if runtime.GOOS == "darwin" && browser.home != "" {
		browser.protectedRoots = append(browser.protectedRoots, strings.ToLower(filepath.Join(browser.home, "Library")))
	}
	return Route{http.MethodGet, directoriesPath, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if len(r.Header.Values("Origin")) == 0 && hasFetchMetadata(r.Header) {
			sites := r.Header.Values("Sec-Fetch-Site")
			if len(sites) != 1 || sites[0] != "same-origin" && sites[0] != "none" {
				writeProblem(w, domain.Forbidden)
				return
			}
		}
		q, err := readRequest(r, "path")
		if err != nil {
			writeProblem(w, err)
			return
		}
		result, err := browser.list(q)
		respond(w, http.StatusOK, result, err)
	}}
}

func resolveDirectorySetting(path string) string {
	if path == "" {
		return ""
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return ""
	}
	for parent := path; ; parent = filepath.Dir(parent) {
		resolved, err := filepath.EvalSymlinks(parent)
		if err == nil {
			path = filepath.Join(resolved, strings.TrimPrefix(path, parent))
			break
		}
		if !errors.Is(err, os.ErrNotExist) || parent == "/" {
			break
		}
	}
	if path != "/" {
		if dir, err := openDirectory(path); err == nil {
			defer dir.Close()
			if canonical, err := canonicalDirectoryPath(dir.Fd()); err == nil {
				return canonical
			}
		}
	}
	return path
}

func withinDirectory(root, path string) bool {
	return root != "" && (path == root || strings.HasPrefix(path, strings.TrimSuffix(root, "/")+"/"))
}

func withinHomeRoots(foldedPath string) bool {
	return withinDirectory("/home", foldedPath) || withinDirectory("/users", foldedPath)
}

func (b directoryBrowser) protected(path string) bool {
	if path == "/" || strings.Contains(path, "/.") {
		return true
	}
	folded := strings.ToLower(path)
	for _, root := range b.protectedRoots {
		if withinDirectory(root, folded) {
			return true
		}
	}
	return withinHomeRoots(folded) && !withinDirectory(strings.ToLower(b.home), folded)
}

func (b directoryBrowser) selectable(path string) bool {
	if path == b.home || filepath.Dir(path) == "/" || path == "/private/tmp" {
		return false
	}
	folded := strings.ToLower(path)
	for _, root := range b.protectedRoots {
		if withinDirectory(folded, root) {
			return false
		}
	}
	return true
}

func validDirectoryPath(path string) bool {
	return bounded(path, maxDirectoryPath) && filepath.IsAbs(path) && path == filepath.Clean(path) && !strings.ContainsRune(path, '\\')
}

func (b directoryBrowser) list(q request) (directoryPage, error) {
	if b.node == "" {
		return directoryPage{}, domain.Unavailable
	}
	path := b.home
	if q.query.Has("path") {
		path = q.query.Get("path")
	} else if path == "" {
		return directoryPage{}, domain.NotFound
	}
	if !validDirectoryPath(path) {
		return directoryPage{}, domain.Invalid
	}
	if b.protected(path) {
		return directoryPage{}, domain.Forbidden
	}
	directory, err := openDirectory(path)
	if err != nil {
		return directoryPage{}, directoryError(err)
	}
	defer directory.Close()
	canonical, err := canonicalDirectoryPath(directory.Fd())
	if err != nil {
		return directoryPage{}, directoryError(err)
	}
	if canonical != path {
		return directoryPage{}, domain.NotFound
	}
	if withinHomeRoots(strings.ToLower(canonical)) && !withinDirectory(b.home, canonical) {
		return directoryPage{}, domain.Forbidden
	}
	entries, err := directory.ReadDir(maxDirectoryScan + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return directoryPage{}, directoryError(err)
	}
	if err := q.ctx.Err(); err != nil {
		return directoryPage{}, err
	}
	parent := filepath.Dir(path)
	result := directoryPage{
		NodeID: b.node, Path: path, Items: make([]directoryItem, 0, min(len(entries), maxDirectories)),
		Selectable: b.selectable(path), Truncated: len(entries) > maxDirectoryScan,
	}
	if path != b.home && !b.protected(parent) {
		result.ParentPath = parent
	}
	for _, entry := range entries[:min(len(entries), maxDirectoryScan)] {
		if !entry.IsDir() {
			continue
		}
		child := filepath.Join(path, entry.Name())
		if !validDirectoryPath(child) || b.protected(child) {
			continue
		}
		if len(result.Items) == maxDirectories {
			result.Truncated = true
			break
		}
		result.Items = append(result.Items, directoryItem{Name: entry.Name(), Path: child})
	}
	sort.Slice(result.Items, func(i, j int) bool { return result.Items[i].Name < result.Items[j].Name })
	return result, nil
}

func openDirectory(path string) (*os.File, error) {
	const flags = unix.O_RDONLY | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC
	fd, err := unix.Open("/", flags, 0)
	if err != nil {
		return nil, err
	}
	for _, part := range strings.Split(strings.TrimPrefix(path, "/"), "/") {
		next, err := unix.Openat(fd, part, flags, 0)
		_ = unix.Close(fd)
		if err != nil {
			return nil, err
		}
		fd = next
	}
	return os.NewFile(uintptr(fd), path), nil
}

func directoryError(err error) error {
	switch {
	case errors.Is(err, os.ErrNotExist), errors.Is(err, unix.ENOTDIR), errors.Is(err, unix.ELOOP):
		return domain.NotFound
	case errors.Is(err, os.ErrPermission):
		return domain.Forbidden
	case errors.Is(err, unix.ENAMETOOLONG):
		return domain.Invalid
	default:
		return domain.Unavailable
	}
}
