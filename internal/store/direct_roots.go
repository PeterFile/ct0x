package store

import "agentworkspace/internal/domain"

func (r repository) DirectProtectedPaths(node domain.ExecutionNodeID) ([]string, error) {
	return readList(r, func(s scanner) (path string, err error) {
		err = s.Scan(&path)
		return
	}, `SELECT root_path FROM projects WHERE node_id=?1 AND root_path<>''
		UNION SELECT root_path FROM project_repositories WHERE node_id=?1 AND removed=0
		UNION SELECT git_common_path FROM project_repositories WHERE node_id=?1 AND removed=0
		ORDER BY 1`, node)
}
