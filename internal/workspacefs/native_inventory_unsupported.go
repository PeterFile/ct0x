//go:build unix && !linux

package workspacefs

import "context"

func captureNativeInventoryRoot(context.Context, NativeInventoryRoot, *nativeInventoryBudget) (nativeInventoryTree, error) {
	return nativeInventoryTree{}, ErrNativeInventoryUnsupported
}
