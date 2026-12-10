package main

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"net"
	"time"

	"IM-system/internal/config"
	"IM-system/internal/domain"
	"IM-system/internal/logger"
	"IM-system/internal/message"
	"IM-system/internal/mq"
	"IM-system/server"

	"github.com/go-sql-driver/mysql"
)

const (
	storageRetryWindow = 15 * time.Second
	storageAttemptTime = 3 * time.Second
	storageProbeDelay  = 5 * time.Second
)

var errStorageRetryExhausted = errors.New("message storage retry window exhausted")

func runMessageConsumer(ctx context.Context, consumer *mq.Consumer, cfg config.MQConfig, db *sql.DB, messages *message.MessageService, im *server.Server) error {
	unavailable := false
	for {
		err := consumer.Run(ctx, func(ctx context.Context, msg domain.Message) error {
			return persistWithRetry(ctx, msg, messages.Persist, func(err error) {
				if err != nil && !unavailable {
					unavailable = true
					im.SetMessageStorageUnavailable(true)
					logger.Log.Warn("message storage unavailable", "error", err)
				}
				if err == nil && unavailable {
					unavailable = false
					im.SetMessageStorageUnavailable(false)
					logger.Log.Info("message storage recovered")
				}
			})
		})
		if !errors.Is(err, errStorageRetryExhausted) {
			return err
		}

		// Run has closed the consumer. Its unacknowledged delivery stays in
		// RabbitMQ while we wait for MySQL, without repeatedly requeuing it.
		logger.Log.Warn("message consumer paused for database recovery")
		for {
			if err := waitForStorageRetry(ctx, storageProbeDelay); err != nil {
				return err
			}
			probeCtx, cancel := context.WithTimeout(ctx, storageAttemptTime)
			err := db.PingContext(probeCtx)
			cancel()
			if err != nil {
				continue
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			next, err := mq.NewConsumer(cfg.URL, cfg.QueueName)
			if err != nil {
				logger.Log.Warn("resume message consumer failed", "error", err)
				continue
			}
			consumer = next
			break
		}
	}
}

func persistWithRetry(
	ctx context.Context,
	msg domain.Message,
	persist func(context.Context, domain.Message) error,
	report func(error),
) error {
	retryCtx, cancel := context.WithTimeout(ctx, storageRetryWindow)
	defer cancel()

	delay := time.Second
	for retryCtx.Err() == nil {
		attemptCtx, finish := context.WithTimeout(retryCtx, storageAttemptTime)
		err := persist(attemptCtx, msg)
		finish()
		if err == nil {
			report(nil)
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !isTemporaryStorageError(err) {
			return err
		}

		report(err)
		if err := waitForStorageRetry(retryCtx, delay); err != nil {
			break
		}
		delay = min(delay*2, 4*time.Second)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return errStorageRetryExhausted
}

func isTemporaryStorageError(err error) bool {
	var mysqlError *mysql.MySQLError
	if errors.As(err, &mysqlError) {
		// MySQL reports connection failures, including shutdown, with SQLSTATE class 08.
		return mysqlError.SQLState[0] == '0' && mysqlError.SQLState[1] == '8'
	}
	var networkError net.Error
	return errors.As(err, &networkError) || errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, driver.ErrBadConn) || errors.Is(err, mysql.ErrInvalidConn) ||
		errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
}

func waitForStorageRetry(ctx context.Context, delay time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(delay):
		return nil
	}
}
