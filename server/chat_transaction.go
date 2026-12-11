package server

import (
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"IM-system/internal/domain"
	"IM-system/internal/logger"
	"IM-system/internal/message"
	"IM-system/internal/protocol"
	"IM-system/user"
)

const (
	chatTransactionWindow = 5 * time.Minute
	chatTransactionLimit  = 4096
)

var (
	errChatTransactionPending  = errors.New("发送结果尚未确认")
	errChatTransactionFull     = errors.New("发送繁忙，请稍后重试")
	errChatTransactionConflict = errors.New("事务 ID 已用于另一条消息")
	errChatTargetUnavailable   = errors.New("目标房间不可用或用户不在线")
)

type chatTransaction struct {
	fingerprint [32]byte
	expires     time.Time
	running     bool
	accepted    bool
	completed   *list.Element
}

type chatTransactionCache struct {
	mu        sync.Mutex
	entries   map[string]chatTransaction
	completed list.List
}

func (c *chatTransactionCache) begin(id string, fingerprint [32]byte) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	if c.entries == nil {
		c.entries = make(map[string]chatTransaction)
	}
	if entry, ok := c.entries[id]; ok {
		if entry.running || now.Before(entry.expires) {
			if entry.fingerprint != fingerprint {
				return false, errChatTransactionConflict
			}
			if entry.running {
				return false, errChatTransactionPending
			}
			if entry.accepted {
				return false, nil
			}
		}
		c.completed.Remove(entry.completed)
		delete(c.entries, id)
	}
	if len(c.entries) >= chatTransactionLimit {
		oldest := c.completed.Front()
		if oldest == nil {
			return false, errChatTransactionFull
		}
		delete(c.entries, oldest.Value.(string))
		c.completed.Remove(oldest)
	}
	c.entries[id] = chatTransaction{fingerprint: fingerprint, running: true}
	return true, nil
}

func (c *chatTransactionCache) finish(id string, accepted bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry := c.entries[id]
	entry.running = false
	entry.accepted = accepted
	entry.expires = time.Now().Add(chatTransactionWindow)
	entry.completed = c.completed.PushBack(id)
	c.entries[id] = entry
}

func (s *Server) handleTransactionSend(sender *user.User, args []string) {
	transactionID := ""
	if len(args) > 0 {
		transactionID = args[0]
	}
	if len(args) != 4 || !protocol.ValidTransactionID(transactionID) {
		s.sendTransactionResult(sender, transactionID, "", "rejected", "无效的发送命令或事务 ID")
		return
	}
	kind := args[1]
	targetID, err := protocol.ParseID(args[2])
	content := strings.TrimSpace(args[3])
	if err != nil || content == "" || (kind == "public" && targetID != 0) ||
		(kind != "public" && (targetID <= 0 || (kind != "private" && kind != "room"))) {
		s.sendTransactionResult(sender, transactionID, "", "rejected", "无效的目标或消息内容")
		return
	}

	id := fmt.Sprintf("chat-%s-%d-%s", kind, sender.ID, transactionID)
	err = s.sendChatTransaction(sender, kind, targetID, content, id)
	switch {
	case err == nil:
		s.sendTransactionResult(sender, transactionID, id, "accepted", "")
	case errors.Is(err, errChatTransactionConflict), errors.Is(err, errChatTargetUnavailable):
		s.sendTransactionResult(sender, transactionID, id, "rejected", err.Error())
	case errors.Is(err, errChatTransactionFull), errors.Is(err, errChatTransactionPending):
		s.sendTransactionResult(sender, transactionID, id, "retry", err.Error())
	case errors.Is(err, errMessageStorageUnavailable):
		s.sendTransactionResult(sender, transactionID, id, "retry", "消息存储暂不可用，请稍后重试")
	default:
		logger.Log.Warn("transactional chat send failed", "message_id", id, "error", err)
		s.sendTransactionResult(sender, transactionID, id, "retry", "暂未确认发送结果")
	}
}

func (s *Server) sendTransactionResult(sender *user.User, transactionID, messageID, status, description string) {
	result, err := json.Marshal(struct {
		Type          string `json:"type"`
		TransactionID string `json:"transaction_id"`
		MessageID     string `json:"message_id,omitempty"`
		Status        string `json:"status"`
		Message       string `json:"message,omitempty"`
	}{"send_result", transactionID, messageID, status, description})
	if err == nil {
		_ = sender.SendMsg(string(result))
	}
}

func (s *Server) sendChatTransaction(sender *user.User, kind string, targetID int64, content, id string) (err error) {
	payload := fmt.Sprintf("%d:%s", targetID, content)
	fingerprint := sha256.Sum256([]byte(payload))
	proceed, err := s.chatTransactions.begin(id, fingerprint)
	if err != nil || !proceed {
		return err
	}
	defer func() { s.chatTransactions.finish(id, err == nil) }()

	nickname, ok := s.GetNickname(sender.ID)
	if !ok {
		return fmt.Errorf("user profile not found")
	}
	msg := domain.Message{ID: id, From: sender.ID, FromNickname: nickname, Content: content, Time: time.Now().UTC()}
	if kind == "public" {
		msg.Type = domain.MessageSystem
		return s.broadcastMessage(msg)
	}

	s.mapLock.RLock()
	switch kind {
	case "room":
		r := s.Rooms[targetID]
		if r == nil || !sender.InRoom(targetID) {
			s.mapLock.RUnlock()
			return errChatTargetUnavailable
		}
		msg.Type, msg.RoomID, msg.RoomName = domain.MessageRoom, targetID, r.Name
	case "private":
		if len(s.OnlineUsers[targetID]) == 0 {
			s.mapLock.RUnlock()
			return errChatTargetUnavailable
		}
		msg.Type, msg.To = domain.MessagePrivate, targetID
	}
	s.mapLock.RUnlock()

	// MQ can redeliver the same ID after an uncertain publish. The consumer
	// uses the MySQL insert result to decide whether to attempt live delivery.
	msg.DeliverAfterPersist = true
	return s.publishMessage(msg)
}

func (s *Server) PersistQueuedMessage(ctx context.Context, msg domain.Message) error {
	if !msg.DeliverAfterPersist {
		return s.messageService.Persist(ctx, msg)
	}
	msg.DeliverAfterPersist = false
	stored, inserted, err := s.messageService.PersistOnce(ctx, msg)
	if errors.Is(err, message.ErrMessageIDConflict) {
		// A conflicting replay must not stop consumption of other messages.
		logger.Log.Warn("discarded conflicting chat transaction", "message_id", msg.ID)
		return nil
	}
	if err != nil || !inserted {
		return err
	}

	s.mapLock.RLock()
	var targets []*user.User
	if stored.Type == domain.MessagePrivate {
		targets = append(targets, s.OnlineUsers[stored.To]...)
	} else {
		targets = s.getRoomUsersUnsafe(stored.RoomID)
	}
	s.mapLock.RUnlock()

	s.enqueueChatMessage(stored, targets)
	return nil
}
