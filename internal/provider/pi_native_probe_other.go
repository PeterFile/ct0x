//go:build !darwin

package provider

import "context"

func probeNativePiControl(context.Context, *executableBinding) {}
