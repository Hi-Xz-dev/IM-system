package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"sync"
	"testing"

	"IM-system/internal/config"
	"IM-system/internal/database"
	"IM-system/internal/domain"
	"IM-system/internal/message"
	"IM-system/internal/repository"
)

func TestPrivateTransactionConcurrentRetry(t *testing.T) {
	if os.Getenv("PRIVATE_TRANSACTION_MYSQL_TEST") == "" {
		t.Skip("set PRIVATE_TRANSACTION_MYSQL_TEST with an isolated MySQL database")
	}
	db, err := database.NewMySQL(config.Load().MySQL)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	ctx := context.Background()
	service := message.NewMessageService(repository.NewMessageRepository(db))
	s := NewServer("", 0, &nicknameAccountService{nickname: "test"}, nil, service, nil)
	target := newRoomTestSession(2)
	s.Online(target)

	var seed [16]byte
	_, _ = rand.Read(seed[:])
	transaction := hex.EncodeToString(seed[:])
	type outcome struct {
		message domain.Message
		err     error
	}
	const retries = 6
	var wg sync.WaitGroup
	outcomes := make([]outcome, retries)
	for i := range outcomes {
		wg.Go(func() {
			outcomes[i].message, outcomes[i].err = s.SendPrivateTransaction(ctx, 1, 2, transaction, "same send")
		})
	}
	wg.Wait()

	first := outcomes[0].message
	for _, outcome := range outcomes {
		if outcome.message.ID != "" {
			first = outcome.message
			break
		}
	}
	if first.ID != "" {
		defer func() {
			if _, err := db.Exec("DELETE FROM messages WHERE message_id = ?", first.ID); err != nil {
				t.Error(err)
			}
		}()
	}
	for _, outcome := range outcomes {
		if outcome.err != nil || outcome.message != first {
			t.Fatalf("retry returned a different result: %+v", outcome)
		}
	}
	if len(target.C) != 1 {
		t.Fatalf("expected one realtime delivery, got %d", len(target.C))
	}
	_, err = s.SendPrivateTransaction(ctx, 1, 2, transaction, "changed content")
	if !errors.Is(err, message.ErrMessageIDConflict) {
		t.Fatalf("expected a transaction conflict, got %v", err)
	}
	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM messages WHERE message_id = ?", first.ID).Scan(&count); err != nil || count != 1 {
		t.Fatalf("expected one history row, got %d: %v", count, err)
	}
}
