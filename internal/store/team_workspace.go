package store

import (
	"errors"
	"fmt"
	"os"

	"agentworkspace/internal/domain"
)

const teamMarker = ".team-host"

func teamDirectoryHost(path string, existing, team bool) (string, error) {
	marker := path + teamMarker
	info, err := os.Lstat(marker)
	if os.IsNotExist(err) {
		if existing && team {
			return "", fmt.Errorf("%w：不能启用个人工作区或缺少主机标识的团队工作区，请指定独立的空目录或恢复完整的团队目录", domain.Invalid)
		}
		return "", nil
	}
	if err != nil {
		return "", storeError("检查团队主机标识失败", err)
	}
	if !team {
		return "", fmt.Errorf("%w：这是团队专用目录，重启时必须指定 --team-workspace", domain.Invalid)
	}
	if !existing || !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > 128 {
		return "", fmt.Errorf("%w：团队工作区不完整，请恢复原团队目录", domain.Invalid)
	}
	data, err := os.ReadFile(marker)
	if err != nil || len(data) == 0 {
		return "", fmt.Errorf("%w：读取团队主机标识失败", errors.Join(domain.Invalid, err))
	}
	return string(data), nil
}

func bindTeamDirectory(path, hostID string) error {
	marker, err := os.OpenFile(path+teamMarker, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if err != nil {
		return storeError("创建团队主机标识失败", err)
	}
	_, err = marker.WriteString(hostID)
	return storeError("保存团队主机标识失败", errors.Join(err, marker.Sync(), marker.Close()))
}
