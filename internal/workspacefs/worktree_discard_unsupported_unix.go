//go:build unix && !linux && !darwin

package workspacefs

func restoreDiscardWorktree(string, string) error {
	return ErrRootChanged
}
