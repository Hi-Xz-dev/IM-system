package server

import (
	"context"
	"errors"
	"fmt"
	"time"

	"IM-system/internal/domain"
)

var errMessageStorageUnavailable = errors.New("message storage temporarily unavailable")

func (s *Server) SetMessageStorageUnavailable(unavailable bool) {
	s.messageStorageUnavailable.Store(unavailable)
}

func (s *Server) publishMessage(msg domain.Message) error {
	if s.isShuttingDown() {
		return fmt.Errorf("server is shutting down")
	}
	if s.messageStorageUnavailable.Load() {
		return errMessageStorageUnavailable
	}
	if s.messagePublisher == nil {
		return fmt.Errorf("message publisher is not configured")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := s.messagePublisher.Publish(ctx, msg); err != nil {
		return fmt.Errorf("publish message: %w", err)
	}
	return nil
}
