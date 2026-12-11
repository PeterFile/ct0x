package provider

import (
	"bufio"
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"

	"agentworkspace/internal/domain"
	"golang.org/x/sys/unix"
)

func (p *Provider) reconcileColdCodexSteer(ctx context.Context, req domain.SteerRequest) domain.SteerReceipt {
	unknown := domain.SteerReceipt{Outcome: domain.SteerUnknown}
	binding, _ := p.observedExecutable("codex")
	if binding == nil || !binding.codexSteer || !binding.selection.Bound() ||
		binding.selection != req.Target.Selection || !binding.current() {
		return unknown
	}
	runtimeDir, err := filepath.EvalSymlinks(p.runtimeDir)
	if err != nil {
		return unknown
	}
	history := filepath.Join(codexHome(filepath.Join(runtimeDir, "history"), req.SessionID), "sessions")
	canonical, err := filepath.EvalSymlinks(history)
	if err != nil || canonical != history {
		return unknown
	}
	root, err := os.OpenRoot(history)
	if err != nil {
		return unknown
	}
	defer root.Close()
	files, err := fs.Glob(root.FS(), "*/*/*/rollout-*-"+req.Target.NativeSessionID+".jsonl")
	if err != nil || len(files) != 1 || ctx.Err() != nil {
		return unknown
	}
	file, err := root.OpenFile(files[0], os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return unknown
	}
	defer file.Close()
	before, err := file.Stat()
	if err != nil || !before.Mode().IsRegular() {
		return unknown
	}
	scan := bufio.NewScanner(file)
	scan.Buffer(make([]byte, 64<<10), maxWireFrame)
	if !hasCodexSteerReceipt(ctx, scan, req) {
		return unknown
	}
	after, err := file.Stat()
	if err != nil || before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) ||
		!binding.current() || ctx.Err() != nil {
		return unknown
	}
	return domain.SteerReceipt{Outcome: domain.SteerAccepted, NativeTurnID: req.Target.NativeTurnID}
}

func hasCodexSteerReceipt(ctx context.Context, scan *bufio.Scanner, req domain.SteerRequest) bool {
	type entry struct {
		Type    string
		Payload json.RawMessage
	}
	var header entry
	var session struct {
		ID, Originator string
		CLIVersion     string `json:"cli_version"`
	}
	if !scan.Scan() || json.Unmarshal(scan.Bytes(), &header) != nil || header.Type != "session_meta" ||
		json.Unmarshal(header.Payload, &session) != nil || session.ID != req.Target.NativeSessionID ||
		session.Originator != "agent_workspace" || session.CLIVersion != req.Target.Selection.Version {
		return false
	}
	matches := 0
	for scan.Scan() {
		var line entry
		if ctx.Err() != nil || json.Unmarshal(scan.Bytes(), &line) != nil {
			return false
		}
		if line.Type != "event_msg" {
			continue
		}
		var event struct {
			Type     string
			ThreadID string `json:"thread_id"`
			TurnID   string `json:"turn_id"`
			Item     struct {
				Type     string
				ClientID string `json:"client_id"`
			}
		}
		if json.Unmarshal(line.Payload, &event) != nil {
			return false
		}
		if event.Type != "item_completed" || event.Item.Type != "UserMessage" || event.Item.ClientID != string(req.MessageID) {
			continue
		}
		if event.ThreadID != req.Target.NativeSessionID || event.TurnID != req.Target.NativeTurnID || matches != 0 {
			return false
		}
		matches++
	}
	return scan.Err() == nil && matches == 1
}
