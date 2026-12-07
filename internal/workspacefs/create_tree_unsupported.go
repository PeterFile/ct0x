//go:build unix && !darwin && !linux

package workspacefs

import "errors"

func renameTreeNoReplace(int, string, int, string) error { return errors.ErrUnsupported }
