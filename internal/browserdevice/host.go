package browserdevice

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"sync"
	"time"

	"agentworkspace/internal/domain"
)

type Host struct {
	mu       sync.Mutex
	panel    sync.Mutex
	browser  *chrome
	revision string
	active   context.Context
	revoke   context.CancelFunc
}

func (h *Host) Status() (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.browser != nil {
		if h.browser.alive() {
			return h.revision, nil
		}
		h.revoke()
		h.browser.close()
		h.browser, h.revision = nil, ""
		return "", changed
	}
	_, err := executable()
	return "", err
}

func (h *Host) Start(ctx context.Context, dir string, parent os.FileInfo) error {
	return h.start(ctx, dir, parent, nil)
}

func (h *Host) start(ctx context.Context, dir string, parent os.FileInfo, extra []string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.browser != nil {
		if h.browser.alive() {
			if !os.SameFile(parent, h.browser.parent) {
				return changed
			}
			return nil
		}
		h.revoke()
		h.browser.close()
		h.browser = nil
	}
	c, err := launch(ctx, dir, parent, extra)
	if err != nil {
		return err
	}
	h.browser = c
	h.revision = rand.Text()
	h.active, h.revoke = context.WithCancel(context.Background())
	return nil
}

func (h *Host) Revoke(stop bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.browser == nil {
		return
	}
	h.revoke()
	if stop {
		h.browser.close()
		h.browser, h.revision = nil, ""
		return
	}
	h.revision = rand.Text()
	h.active, h.revoke = context.WithCancel(context.Background())
}

func (h *Host) Confirm(parent context.Context, revision string, in domain.BrowserReview) (domain.BrowserApproval, error) {
	if !h.panel.TryLock() {
		return domain.BrowserApproval{}, domain.Problem{Code: domain.Conflict, Message: "请先完成主机上正在等待的网页分享确认"}
	}
	defer h.panel.Unlock()
	h.mu.Lock()
	c, active := h.browser, h.active
	valid := c != nil && h.revision == revision && c.alive()
	h.mu.Unlock()
	if !valid {
		return domain.BrowserApproval{}, changed
	}
	ctx, cancel := context.WithTimeout(parent, 2*time.Minute)
	defer cancel()
	stop := context.AfterFunc(active, cancel)
	defer stop()
	s, err := c.selected(ctx)
	if err != nil {
		return domain.BrowserApproval{}, err
	}
	if err = s.confirm(ctx, in); err != nil {
		s.close()
		return domain.BrowserApproval{}, err
	}
	if active.Err() != nil || !s.current(ctx) {
		s.close()
		return domain.BrowserApproval{}, changed
	}
	used := false
	document := sha256.Sum256([]byte(s.BrowserContextID + "\x00" + s.TargetID + "\x00" + s.document.LoaderID + "\x00" + s.document.URL))
	digest := sha256.Sum256([]byte(s.text))
	return domain.BrowserApproval{
		Document: hex.EncodeToString(document[:]), Digest: hex.EncodeToString(digest[:]),
		Close: s.close,
		Dispatch: func(ctx context.Context, send domain.BrowserSend) error {
			if active.Err() != nil || !s.current(ctx) {
				return changed
			}
			return send(s.text, func(write func() error) error {
				if !c.safe() {
					return changed
				}
				h.mu.Lock()
				defer h.mu.Unlock()
				if used || active.Err() != nil || ctx.Err() != nil || h.browser != c || h.revision != revision || s.moved.Load() || c.stopped.Load() {
					return changed
				}
				used = true
				return write()
			})
		},
	}, nil
}
