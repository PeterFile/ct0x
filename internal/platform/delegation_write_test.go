package platform_test

import (
	"testing"
	"time"
)

func nextTaskRun(t *testing.T, runs <-chan taskRun) taskRun {
	t.Helper()
	select {
	case r := <-runs:
		return r
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for task run")
		return taskRun{}
	}
}

func assertNoTaskRun(t *testing.T, runs <-chan taskRun, wait time.Duration) {
	t.Helper()
	select {
	case r := <-runs:
		close(r.release)
		t.Fatalf("unexpected run launched prematurely: member=%s reason=%s", r.identity.MemberID, r.identity.TurnID)
	case <-time.After(wait):
	}
}
