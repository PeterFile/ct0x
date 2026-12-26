package platform

import (
	"bufio"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"

	"agentworkspace/internal/artifactfs"
	"agentworkspace/internal/domain"
)

func attachmentURL(scope domain.Scope, id domain.ID) string {
	return "/api/v1/projects/" + string(scope.ProjectID) + "/channels/" + string(scope.ChannelID) + "/attachments/" + string(id) + "/content"
}

func (s *Service) UploadAttachment(ctx context.Context, scope domain.Scope, name string, body io.Reader, key string) (domain.Attachment, error) {
	if _, err := s.Channel(ctx, scope); err != nil {
		return domain.Attachment{}, err
	}
	file, mutation, err := s.storeUpload(name, body, key)
	if err != nil {
		return domain.Attachment{}, err
	}
	file.Scope = scope
	return guardedMutation(ctx, s, "upload_attachment", domain.LocalUser, scopeID(scope), mutation, func(tx domain.Transaction) error {
		_, err := tx.Channel(scope)
		return err
	}, func(tx domain.Transaction, _ *[]domain.Event) (domain.Attachment, error) {
		if err := requireActiveScope(tx, scope); err != nil {
			return domain.Attachment{}, err
		}
		return file, tx.InsertAttachment(file)
	})
}

func (s *Service) storeUpload(name string, body io.Reader, key string) (domain.Attachment, domain.Mutation, error) {
	if key == "" || strings.TrimSpace(name) == "" || name == "." || name == ".." || len(name) > 2048 ||
		!utf8.ValidString(name) || strings.ContainsAny(name, "/\\") || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return domain.Attachment{}, domain.Mutation{}, domain.Invalid
	}
	reader := bufio.NewReader(body)
	prefix, err := reader.Peek(512)
	if err != nil && !errors.Is(err, io.EOF) {
		return domain.Attachment{}, domain.Mutation{}, err
	}
	mediaType := http.DetectContentType(prefix)
	blob, err := s.blobs.Put(reader)
	if errors.Is(err, artifactfs.ErrTooLarge) {
		return domain.Attachment{}, domain.Mutation{}, domain.Problem{Code: domain.Invalid, Message: "附件超过大小上限"}
	}
	if err != nil {
		return domain.Attachment{}, domain.Mutation{}, err
	}
	mutation := domain.Mutation{Key: key, PayloadSHA256: hash(name + "\x00" + blob.Hash)}
	file := domain.Attachment{ID: newID(), Name: name, MediaType: mediaType, BlobHash: blob.Hash, Size: blob.Size,
		AuthorID: domain.LocalUser, CreatedAt: now()}
	return file, mutation, nil
}

func (s *Service) AttachmentContent(ctx context.Context, scope domain.Scope, id domain.ID) (domain.AttachmentContent, error) {
	file, err := view(ctx, s, func(r domain.Reader) (domain.Attachment, error) { return r.Attachment(scope, id) })
	if err != nil {
		return domain.AttachmentContent{}, err
	}
	return s.attachmentPage(ctx, file, 0, max(1, int(file.Size)))
}

func (s *Service) attachmentPage(ctx context.Context, file domain.Attachment, offset int64, length int) (domain.AttachmentContent, error) {
	part, err := s.blobs.ReadBlobPage(ctx, artifactfs.Blob{Hash: file.BlobHash, Size: file.Size}, offset, length, false)
	if errors.Is(err, artifactfs.ErrRange) {
		return domain.AttachmentContent{}, domain.Invalid
	}
	if err != nil {
		return domain.AttachmentContent{}, err
	}
	out := domain.AttachmentContent{Attachment: file, Offset: offset, Encoding: part.Encoding}
	if part.Encoding == "base64" {
		out.Content = base64.StdEncoding.EncodeToString(part.Data)
	} else {
		out.Content = string(part.Data)
	}
	if next := offset + int64(len(part.Data)); next < file.Size {
		out.NextOffset = &next
	}
	return out, nil
}

func (s *Service) readAttachment(ctx context.Context, id domain.ExecutionIdentity, in domain.ToolReadAttachmentInput) (domain.AttachmentContent, error) {
	authorize := func(r domain.Reader) (domain.Attachment, error) {
		a, err := memberAccess(r, id, domain.ToolReadAttachment)
		if err != nil {
			return domain.Attachment{}, err
		}
		if err := requireActiveScope(r, id.Scope); err != nil {
			return domain.Attachment{}, err
		}
		file, err := r.Attachment(id.Scope, in.AttachmentID)
		if err != nil {
			return domain.Attachment{}, err
		}
		if file.SourceMessageID == "" {
			return domain.Attachment{}, domain.Forbidden
		}
		if queuedDelegateTurn(a.wakeup.Reason) != "" {
			trigger, err := r.Delivery(id.Scope, a.turn.DeliveryID)
			if err != nil {
				return domain.Attachment{}, err
			}
			if trigger.MessageID != file.SourceMessageID {
				return domain.Attachment{}, domain.Forbidden
			}
		}
		if a.task.ID != "" {
			return file, requireTaskHistoryMessage(r, id.Scope, a.task.ID, file.SourceMessageID)
		}
		ok, err := r.AttachmentDelivered(id.Scope, file.SourceMessageID, id.MemberID)
		if err != nil {
			return domain.Attachment{}, err
		}
		if !ok {
			return domain.Attachment{}, domain.Forbidden
		}
		return file, nil
	}
	file, err := view(ctx, s, authorize)
	if err != nil {
		return domain.AttachmentContent{}, err
	}
	length := in.Length
	if length == 0 {
		length = domain.MaxWorkspaceReadChunkBytes
	}
	out, err := s.attachmentPage(ctx, file, in.Offset, length)
	if err != nil {
		return domain.AttachmentContent{}, err
	}
	err = s.update(ctx, func(tx domain.Transaction, events *[]domain.Event) error {
		current, err := authorize(tx)
		if err != nil {
			return err
		}
		if current != file {
			return domain.PreconditionFailed
		}
		return auditTurnRead(tx, events, id, "attachment_read", in)
	})
	if err != nil {
		return domain.AttachmentContent{}, err
	}
	return out, nil
}
