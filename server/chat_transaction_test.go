package server

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"os"
	"testing"
	"time"

	"IM-system/internal/config"
	"IM-system/internal/database"
	"IM-system/internal/domain"
	"IM-system/internal/logger"
	"IM-system/internal/message"
	"IM-system/internal/repository"
	"IM-system/room"
)

func TestChatTransactionRetry(t *testing.T) {
	const id = "0123456789abcdef0123456789abcdef"
	var published []domain.Message
	s := NewServer("", 0, nil, nil, nil, testMessagePublisher{publish: func(_ context.Context, msg domain.Message) error {
		published = append(published, msg)
		return nil
	}})
	sender, target := newRoomTestSession(1), newRoomTestSession(2)
	s.Online(sender)
	s.Online(target)
	// Discard presence messages so the broadcast assertions count only the test chat.
	<-s.Message
	<-s.Message

	s.AddRoom(room.NewRoom(1, "test"))
	s.mapLock.Lock()
	s.joinRoomUnsafe(sender, 1)
	s.mapLock.Unlock()

	for _, entry := range []struct{ kind, target string }{{"public", "0"}, {"room", "1"}, {"private", "2"}} {
		send := func(body, want string) string {
			t.Helper()
			s.DoMessage(sender, "send|"+id+"|"+entry.kind+"|"+entry.target+"|"+body)
			select {
			case data := <-sender.C:
				var result struct {
					Status string
					ID     string `json:"message_id"`
				}
				if err := json.Unmarshal([]byte(data), &result); err != nil || result.Status != want {
					t.Fatalf("%s: expected %q, got %q, %v", entry.kind, want, data, err)
				}
				return result.ID
			default:
				t.Fatalf("%s: missing send result", entry.kind)
				return ""
			}
		}
		first := send("a|b", "accepted")
		if second := send("a|b", "accepted"); first == "" || first != second {
			t.Fatalf("%s: expected stable message IDs, got %q and %q", entry.kind, first, second)
		}
		send("different payload", "rejected")
	}

	if len(s.Message) != 1 {
		t.Fatalf("expected one public broadcast, got %d", len(s.Message))
	}
	if len(published) != 2 || len(target.C) != 0 {
		t.Fatalf("expected one publish per persistent transaction and no immediate push, got %d publishes and %d pushes", len(published), len(target.C))
	}
	for _, msg := range published {
		if msg.Content != "a|b" || !msg.DeliverAfterPersist {
			t.Fatalf("unexpected transactional message: %+v", msg)
		}
	}
}

func TestQueuedChatTransactionRedelivery(t *testing.T) {
	if os.Getenv("PRIVATE_TRANSACTION_MYSQL_TEST") == "" {
		t.Skip("set PRIVATE_TRANSACTION_MYSQL_TEST with an isolated MySQL database")
	}
	logger.Init()
	db, err := database.NewMySQL(config.Load().MySQL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	service := message.NewMessageService(repository.NewMessageRepository(db))
	s := NewServer("", 0, nil, nil, service, nil)
	target := newRoomTestSession(902)
	s.Online(target)

	msg := domain.Message{
		ID: "chat-private-901-" + rand.Text(), Type: domain.MessagePrivate,
		From: 901, FromNickname: "sender", To: target.ID, Content: "original",
		Time: time.Now().UTC(), DeliverAfterPersist: true,
	}
	t.Cleanup(func() {
		if _, err := db.Exec("DELETE FROM messages WHERE message_id = ?", msg.ID); err != nil {
			t.Error(err)
		}
	})
	for _, content := range []string{"original", "original", "conflicting replay"} {
		msg.Content = content
		if err := s.PersistQueuedMessage(t.Context(), msg); err != nil {
			t.Fatal(err)
		}
	}
	if got := len(target.C); got != 1 {
		t.Fatalf("expected one realtime delivery across replays, got %d", got)
	}
	var stored string
	if err := db.QueryRow("SELECT content FROM messages WHERE message_id = ?", msg.ID).Scan(&stored); err != nil || stored != "original" {
		t.Fatalf("expected original content, got %q: %v", stored, err)
	}
}
