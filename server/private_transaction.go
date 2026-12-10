package server

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"IM-system/internal/domain"
	"IM-system/user"
)

var ErrPrivateRecipientNotFound = errors.New("private message recipient not found")

// SendPrivateTransaction stores a message before acknowledging it. Only the
// request that inserts the row attempts real-time delivery.
func (s *Server) SendPrivateTransaction(ctx context.Context, senderID, targetID int64, transactionID, content string) (domain.Message, error) {
	nickname, ok := s.GetNickname(senderID)
	if !ok {
		var err error
		nickname, err = s.authService.GetNickname(ctx, senderID)
		if err != nil {
			return domain.Message{}, err
		}
	}
	if _, err := s.authService.GetNickname(ctx, targetID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return domain.Message{}, ErrPrivateRecipientNotFound
		}
		return domain.Message{}, err
	}

	// The validated transaction ID is scoped to the authenticated sender.
	// The prefix also keeps these IDs distinct from legacy randomly generated IDs.
	msg := domain.Message{
		ID:   fmt.Sprintf("pm-%d-%s", senderID, transactionID),
		Type: domain.MessagePrivate, From: senderID, FromNickname: nickname, To: targetID,
		Content: content, Time: time.Now().UTC().Truncate(time.Second),
	}
	stored, inserted, err := s.messageService.PersistOnce(ctx, msg)
	if err != nil {
		return domain.Message{}, err
	}
	if inserted {
		s.mapLock.RLock()
		targets := append([]*user.User(nil), s.OnlineUsers[targetID]...)
		s.mapLock.RUnlock()
		s.enqueuePrivateMessage(stored, targets)
	}
	return stored, nil
}
