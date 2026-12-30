package platform

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"agentworkspace/internal/artifactfs"
	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
)

type retentionStore struct {
	domain.Store
}

func (retentionStore) View(ctx context.Context, fn func(domain.Reader) error) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(12 * time.Second):
		return fn(retentionReader{})
	}
}

type retentionReader struct{ domain.Reader }

func (retentionReader) ArtifactEntrypoints(domain.ID, string, []string) ([]string, error) {
	return nil, nil
}
func (retentionReader) Delivery(domain.Scope, domain.ID) (domain.Delivery, error) {
	return domain.Delivery{}, domain.NotFound
}

func TestLocalRetentionBudget(t *testing.T) {
	for _, mode := range []string{"unchanged", "slow", "private", "cancel", "deadline"} {
		t.Run(mode, func(t *testing.T) {
			dir, key, _, err := workspacefs.ResolveRoot(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			before, err := workspacefs.ObserveProject(t.Context(), workspacefs.NativeInventoryRoot{Path: dir, ResourceKey: key})
			if err != nil {
				t.Fatal(err)
			}
			const body = "可验证的文件"
			if mode != "unchanged" {
				if err := os.WriteFile(filepath.Join(dir, "report.md"), []byte(body), 0600); err != nil {
					t.Fatal(err)
				}
			}
			root, err := os.OpenRoot(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			blobs, err := artifactfs.New(root, 40<<20)
			if err != nil {
				t.Fatal(err)
			}
			defer blobs.Close()
			a := artifactCapture{service: &Service{blobs: blobs, db: retentionStore{}}, remaining: 1 << 30}
			job := run{projectBefore: before}
			if mode == "private" {
				job.projectBefore = nil
				job.taskBefore = before
			}
			synctest.Test(t, func(t *testing.T) {
				limit := time.Minute
				if mode == "deadline" {
					limit = 5 * time.Second
				}
				ctx, cancel := context.WithTimeout(t.Context(), limit)
				defer cancel()
				if mode == "cancel" {
					cancel()
				}
				start := time.Now()
				a.captureLocal(ctx, job)
				switch mode {
				case "cancel", "unchanged":
					if len(a.versions) != 0 || time.Since(start) != 0 {
						t.Fatalf("无可用变更时仍等待或留存了文件 %+v", a.versions)
					}
				case "deadline":
					if time.Since(start) != limit || len(a.versions) != 1 || a.versions[0].Unavailable != "留存时间不足" || a.versions[0].Digest != "" {
						t.Fatalf("未尊重调用方时限 %+v", a.versions)
					}
				default:
					if time.Since(start) != 12*time.Second || len(a.versions) != 1 || a.versions[0].Digest != hash(body) || a.versions[0].Private != (mode == "private") {
						t.Fatalf("留存受回执时限影响 %+v", a.versions)
					}
				}
			})
		})
	}
}

type cancelRetentionReader struct{ cancel context.CancelFunc }

func (r cancelRetentionReader) Read(buf []byte) (int, error) {
	r.cancel()
	return copy(buf, "短"), io.EOF
}

func TestRetentionCancellationDuringRead(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s := Service{}
	got, err := s.storeArtifact(ctx, cancelRetentionReader{cancel}, 128)
	if !errors.Is(err, context.Canceled) || got.Digest != "" || len(got.Chunks) > 0 {
		t.Fatalf("中断读取返回了错误的留存状态 %+v %v", got, err)
	}
}
