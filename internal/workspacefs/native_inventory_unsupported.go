//go:build unix && !linux && !darwin

package workspacefs

import "context"

func captureNativeInventoryRoot(context.Context, NativeInventoryRoot, *nativeInventoryBudget) (nativeInventoryTree, error) {
	return nativeInventoryTree{}, ErrNativeInventoryUnsupported
}

func nativeInventoryBootID() (string, error) {
	return "", ErrNativeInventoryUnsupported
}
