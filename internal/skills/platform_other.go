//go:build !linux && !darwin

package skills

import "os"

// Fail closed until handle-relative containment and special-file opens are tested.
const readFlags = 0
const supportedPlatform = false

func safeImportEntry(os.FileInfo, os.FileInfo) bool { return false }

func directoryID(*os.Root) string { return "" }
