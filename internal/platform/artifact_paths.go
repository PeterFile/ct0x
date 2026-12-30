package platform

import (
	"path"
	"strings"

	"agentworkspace/internal/workspacefs"
)

func captureArtifactPath(name, request string, ignored, task bool, action string) bool {
	if !workspacefs.ArtifactPath(name) {
		return false
	}
	if task {
		return true
	}
	if strings.Contains(request, name) {
		return true
	}
	build := false
	dir := ""
	for part := range strings.SplitSeq(path.Dir(name), "/") {
		dir = path.Join(dir, part)
		switch strings.ToLower(part) {
		case "dist", "build", "out", "coverage", "target":
			build = true
		}
		if build && strings.Contains(request, dir+"/") {
			return true
		}
	}
	if ignored {
		return false
	}
	if !build || action != "add" || strings.Contains(request, path.Base(name)) {
		return true
	}
	switch artifactExtension(name) {
	case ".map", ".o", ".obj", ".a", ".pcm", ".class", ".pyc", ".pdb", ".d", ".rlib", ".rmeta", ".tsbuildinfo":
		return false
	}
	return true
}
