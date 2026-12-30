package skills

import (
	"embed"
	"io/fs"
	"strings"

	"agentworkspace/internal/domain"
)

//go:embed bundled/*/SKILL.md bundled/*/LICENSE.txt bundled/*/references/*.md
var bundledFiles embed.FS

func Bundled() ([]*Snapshot, error) {
	entries, err := bundledFiles.ReadDir("bundled")
	if err != nil {
		return nil, err
	}
	var snapshots []*Snapshot
	for _, entry := range entries {
		base := "bundled/" + entry.Name()
		files := make(map[string]string)
		err := fs.WalkDir(bundledFiles, base, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			raw, err := bundledFiles.ReadFile(path)
			if err != nil {
				return err
			}
			files[strings.TrimPrefix(path, base+"/")] = string(raw)
			return nil
		})
		if err != nil {
			return nil, err
		}
		snapshot, err := snapshotFromFiles(entry.Name(), files)
		if err != nil {
			return nil, err
		}
		snapshot.entry.Source = domain.BuiltinSkill
		snapshots = append(snapshots, snapshot)
	}
	return snapshots, nil
}
