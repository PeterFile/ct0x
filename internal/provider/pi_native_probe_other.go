//go:build !darwin && !linux

package provider

import "context"

func probeNativePiControl(context.Context, *executableBinding) {}
