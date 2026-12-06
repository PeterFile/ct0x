//go:build unix && !darwin && !linux

package workspacefs

import "errors"

func exchangeEntries(int, string, string) error { return errors.ErrUnsupported }
