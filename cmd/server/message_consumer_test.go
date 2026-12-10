package main

import (
	"context"
	"database/sql/driver"
	"errors"
	"net"
	"testing"
	"testing/synctest"
	"time"

	"IM-system/internal/domain"
	"IM-system/internal/message"

	"github.com/go-sql-driver/mysql"
)

func TestPersistWithRetry(t *testing.T) {
	t.Run("recovers with the same message", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			msg := domain.Message{ID: "original"}
			start := time.Now()
			var attempts []time.Duration
			var reports []error
			err := persistWithRetry(t.Context(), msg, func(ctx context.Context, got domain.Message) error {
				if got != msg {
					t.Fatalf("message changed on retry: %+v", got)
				}
				deadline, ok := ctx.Deadline()
				if !ok || time.Until(deadline) != storageAttemptTime {
					t.Fatal("missing per-attempt deadline")
				}
				attempts = append(attempts, time.Since(start))
				if len(attempts) < 3 {
					return &net.DNSError{IsNotFound: true}
				}
				return nil
			}, func(err error) { reports = append(reports, err) })
			if err != nil || len(attempts) != 3 || attempts[1] != time.Second || attempts[2] != 3*time.Second {
				t.Fatalf("expected recovery after two backoff intervals, got %v, %v", attempts, err)
			}
			if len(reports) != 3 || reports[0] == nil || reports[2] != nil {
				t.Fatalf("expected unavailable then recovered reports, got %v", reports)
			}
		})
	})

	t.Run("returns control after the short retry window", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			start := time.Now()
			err := persistWithRetry(t.Context(), domain.Message{}, func(context.Context, domain.Message) error {
				return &mysql.MySQLError{Number: 1053, SQLState: [5]byte{'0', '8', 'S', '0', '1'}}
			}, func(error) {})
			if !errors.Is(err, errStorageRetryExhausted) || time.Since(start) != storageRetryWindow {
				t.Fatalf("expected retry exhaustion at %v, got %v after %v", storageRetryWindow, err, time.Since(start))
			}
		})
	})

	t.Run("shutdown cancels backoff", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			start := time.Now()
			time.AfterFunc(100*time.Millisecond, cancel)
			err := persistWithRetry(ctx, domain.Message{}, func(context.Context, domain.Message) error {
				return driver.ErrBadConn
			}, func(error) {})
			if !errors.Is(err, context.Canceled) || time.Since(start) != 100*time.Millisecond {
				t.Fatalf("expected early shutdown, got %v after %v", err, time.Since(start))
			}
		})
	})

	t.Run("permanent message error is not retried", func(t *testing.T) {
		err := persistWithRetry(t.Context(), domain.Message{}, func(context.Context, domain.Message) error {
			return message.ErrMessageIDConflict
		}, func(error) { t.Fatal("transaction conflict reported as a database outage") })
		if !errors.Is(err, message.ErrMessageIDConflict) {
			t.Fatalf("expected transaction conflict, got %v", err)
		}
	})
}
