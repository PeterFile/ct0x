package platform

import (
	"bytes"
	"context"
	"io"

	"agentworkspace/internal/domain"
)

func (s *Service) relayBlob(d domain.RelayDispatch) ([]byte, error) {
	if d.State != "succeeded" || d.Size < 1 || d.Size > relayFileLimit || len(d.Digest) != 64 {
		return nil, domain.PreconditionFailed
	}
	file, err := s.blobs.Open(d.Digest)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, relayFileLimit+1))
	if err != nil || int64(len(data)) != d.Size || hash(string(data)) != d.Digest || !relayText(data) || publicHandoffText(string(data)) != string(data) {
		return nil, domain.PreconditionFailed
	}
	return data, nil
}

func (s *Service) storeRelayFile(w *relayWorkspace) (domain.RelayDispatch, error) {
	var d domain.RelayDispatch
	data, err := w.Collect()
	if err != nil || !relayText(data) || publicHandoffText(string(data)) != string(data) {
		return d, domain.PreconditionFailed
	}
	blob, err := s.blobs.Put(bytes.NewReader(data))
	if err != nil {
		return d, err
	}
	if blob.Size != int64(len(data)) || blob.Hash != hash(string(data)) {
		return d, domain.PreconditionFailed
	}
	d.Digest, d.Size = blob.Hash, blob.Size
	return d, nil
}

func (s *Service) relayFiles(r domain.Reader, c domain.DirectChat, p domain.BotRelay, count, want int) (domain.RelayFile, error) {
	var file domain.RelayFile
	if count < 1 || count > len(p.Tasks) || count > len(p.Dispatches) || want < 1 || want > count {
		return file, domain.Forbidden
	}
	previous := ""
	for i := 0; i < count; i++ {
		h, err := relayDispatch(r, c, p, i)
		if err != nil {
			return domain.RelayFile{}, err
		}
		task, d := p.Tasks[i], p.Dispatches[i]
		if task.Input != previous || !relayFileName(task.Output) || h.State != domain.HandoffReported || h.ReportID == "" {
			return domain.RelayFile{}, domain.Forbidden
		}
		t, err := r.DirectTurn(h.TurnID)
		if err != nil {
			return domain.RelayFile{}, err
		}
		if t.ChatID != h.DeliveryChatID || t.State != domain.RunSucceeded || t.ProcessExitedAt == nil || t.AcceptedAt == nil ||
			t.Receipt == nil || t.Receipt.State != domain.RunSucceeded || t.Receipt.Process != t.Process || t.Receipt.Provider == nil ||
			t.Receipt.Provider.Trust != domain.OSKernelSandbox || t.Receipt.BoundaryEnforcement != domain.BoundaryEnforced {
			return domain.RelayFile{}, domain.PreconditionFailed
		}
		reply, err := r.DirectMessage(t.ChatID, t.ReplyMessageID)
		if err != nil || reply.SenderID != task.RecipientID || reply.SourceKind != domain.SourceMember {
			return domain.RelayFile{}, domain.PreconditionFailed
		}
		if i == len(p.Tasks)-1 {
			report, err := r.DirectMessage(c.ID, h.ReportID)
			if err != nil || report.SourceKind != domain.SourceMember || report.SenderID != h.RecipientID || report.ReplyToMessageID != p.ID || report.Content != reply.Content {
				return domain.RelayFile{}, domain.PreconditionFailed
			}
		} else if h.ReportID != d.ProgressID {
			return domain.RelayFile{}, domain.PreconditionFailed
		}
		data, err := s.relayBlob(d)
		if err != nil {
			return domain.RelayFile{}, err
		}
		if want == i+1 {
			file = domain.RelayFile{Name: task.Output, Data: data}
		}
		previous = task.Output
	}
	return file, nil
}

func (s *Service) BotRelayFile(ctx context.Context, chat, id domain.ID, step int) (domain.RelayFile, error) {
	return view(ctx, s, func(r domain.Reader) (domain.RelayFile, error) {
		c, p, err := s.relayOrigin(ctx, r, chat, id)
		if err != nil {
			return domain.RelayFile{}, err
		}
		if p.State != "succeeded" || len(p.Dispatches) != len(p.Tasks) || step < 1 || step > len(p.Tasks) {
			return domain.RelayFile{}, domain.Forbidden
		}
		if err := s.checkRelay(ctx, r, c, p); err != nil {
			return domain.RelayFile{}, err
		}
		return s.relayFiles(r, c, p, len(p.Tasks), step)
	})
}
