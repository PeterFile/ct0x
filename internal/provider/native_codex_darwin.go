package provider

import (
	"context"

	"agentworkspace/internal/domain"
)

func inspectNativeWorker(ctx context.Context, want domain.NativeWorkerIdentity) (domain.ProcessState, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if !want.Valid() || want.Sandbox != "darwin-seatbelt" {
		return domain.ProcessMismatch, nil
	}
	return inspectProcess(ctx, domain.ProcessIdentity{PID: want.PID, PGID: want.PGID, BootID: want.BootID, StartedAt: want.StartedAt})
}
