package server

import (
	"IM-system/internal/domain"
	"IM-system/internal/logger"
	"IM-system/internal/protocol"

	"IM-system/user"

	"encoding/json"
	"errors"
	"fmt"
)

func (s *Server) sendHistory(usr *user.User, response protocol.HistoryResponse) {
	// 仓储按从新到旧排序，聊天命令继续按从旧到新展示。
	ordered := make([]domain.Message, len(response.Messages))
	for i, msg := range response.Messages {
		ordered[len(ordered)-1-i] = msg
	}
	response.Type = protocol.HistoryResponseType
	response.Messages = ordered

	data, err := json.Marshal(response)
	if err != nil {
		logger.Log.Error("encode history response failed", "user_id", usr.ID, "error", err)
		return
	}
	if err := usr.SendMsg(string(data)); err != nil {
		logger.Log.Warn("send history response failed", "user_id", usr.ID, "error", err)
	}
}

func (s *Server) sendCommandError(usr *user.User, cmd domain.CommandType, code, message string) {
	data, err := json.Marshal(protocol.ErrorResponse{
		Type: "error", Command: cmd, Code: code, Message: message,
	})
	if err != nil {
		logger.Log.Error("encode command error response failed", "command", cmd, "error", err)
		return
	}
	if err := usr.SendMsg(string(data)); err != nil {
		logger.Log.Warn("send command error response failed", "user_id", usr.ID, "command", cmd, "error", err)
	}
}

// SendSystemMessage 系统消息
func (s *Server) SendSystemMessage(
	u *user.User,
	content string,
) error {
	msg := domain.SystemMessage(content)
	data, err := protocol.EncodeMessage(msg)
	if err != nil {
		return fmt.Errorf("encode system message: %w", err)
	}
	return u.SendMsg(string(data))
}

// SendSystemMessage 创建房间系统消息
func (s *Server) SendSystemRoomMessage(
	roomID int64,
	u *user.User,
	content string,
) error {

	msg := domain.SystemMessage(content)

	msg.RoomID = roomID

	data, err := protocol.EncodeMessage(msg)
	if err != nil {
		return fmt.Errorf("encode system message: %w", err)
	}
	return u.SendMsg(string(data))
}

// SendPrivateMessage 私聊消息
func (s *Server) SendPrivateMessage(
	sender *user.User,
	targets []*user.User,
	targetID int64,
	content string,
) error {
	nickname, ok := s.GetNickname(sender.ID)

	if !ok {
		return fmt.Errorf("user profile not found")
	}

	msg := domain.NewMessage(
		domain.MessagePrivate,
		sender.ID,
		nickname,
		content,
	)
	msg.To = targetID
	if err := s.publishMessage(msg); err != nil {
		return err
	}

	if s.enqueueChatMessage(msg, targets) == 0 {
		return errPrivateNotEnqueued
	}
	return nil
}

var errPrivateNotEnqueued = errors.New("all target sessions failed to enqueue message")

func (s *Server) enqueueChatMessage(msg domain.Message, targets []*user.User) int {
	data, err := protocol.EncodeMessage(msg)
	if err != nil {
		logger.Log.Error("encode chat message failed", "message_id", msg.ID, "error", err)
		return 0
	}
	payload := string(data)
	enqueued := 0
	for _, u := range targets {
		if err := u.SendMsg(payload); err != nil {
			logger.Log.Warn("enqueue chat message failed", "target_id", u.ID, "error", err)
			continue
		}
		enqueued++
	}
	return enqueued
}

// SendRoomMessage 房间消息
func (s *Server) SendRoomMessage(
	sender *user.User,
	users []*user.User,
	roomID int64,
	roomName string,
	content string,
) error {
	nickname, ok := s.GetNickname(sender.ID)

	if !ok {
		return fmt.Errorf("user profile not found")
	}

	msg := domain.NewMessage(
		domain.MessageRoom,
		sender.ID,
		nickname,
		content,
	)
	msg.RoomID = roomID
	msg.RoomName = roomName

	if err := s.publishMessage(msg); err != nil {
		return err
	}

	data, err := protocol.EncodeMessage(msg)
	if err != nil {
		return fmt.Errorf("encode room message: %w", err)
	}

	for _, u := range users {
		if err := u.SendMsg(string(data)); err != nil {
			logger.Log.Warn(
				"send room message failed",
				"user_id", u.ID,
				"error", err,
			)
		}
	}
	return nil
}

// BroadcastSystemMessage 全服广播（From=发送者信息）
func (s *Server) BroadcastSystemMessage(
	usr *user.User,
	content string,
) error {

	nickname, ok := s.GetNickname(usr.ID)
	if !ok {
		return fmt.Errorf("user profile not found")
	}

	return s.broadcastSystemMessage(usr.ID, nickname, content)
}

func (s *Server) broadcastSystemMessage(userID int64, nickname, content string) error {
	msg := domain.NewMessage(
		domain.MessageSystem,
		userID,
		nickname,
		content,
	)
	return s.broadcastMessage(msg)
}

func (s *Server) broadcastMessage(msg domain.Message) error {
	data, err := protocol.EncodeMessage(msg)
	if err != nil {
		return fmt.Errorf("encode broadcast message: %w", err)
	}

	select {
	case <-s.done:
		return fmt.Errorf("server is shutting down")
	case s.Message <- string(data):
		return nil
	}
}
