package server

import (
	"testing"

	"IM-system/internal/logger"
	"IM-system/room"
	"IM-system/user"
)

// 衡量应用进程内向 1000 个连接队列广播的成本。
func BenchmarkBroadcastMessage(b *testing.B) {
	logger.Init()
	s := NewServer("127.0.0.1", 8080, nil, nil, nil, testMessagePublisher{})

	const roomID int64 = 1
	const roomName = "room1"
	const recipientCount = 1000

	s.AddRoom(room.NewRoom(roomID, roomName))
	users := make([]*user.User, 0, recipientCount)

	s.mapLock.Lock()
	for i := range recipientCount {
		// 保留生产代码的发送队列容量，用 nil 连接模拟接收端。
		u := user.NewUser(nil, int64(i+1), "user", "")
		// 同时登记在线连接和资料，再加入房间。直接更新成员关系以跳过入房通知。
		s.onlineLocked(u, u.Nickname)
		s.joinRoomUnsafe(u, roomID)
		users = append(users, u)
	}
	roomUsers := s.getRoomUsersUnsafe(roomID)
	s.mapLock.Unlock()

	if got := len(roomUsers); got != recipientCount {
		b.Fatalf("room recipients = %d, want %d", got, recipientCount)
	}

	sender := users[0]
	send := func() {
		b.Helper()
		if err := s.SendRoomMessage(sender, roomUsers, roomID, roomName, "hello"); err != nil {
			b.Fatal(err)
		}
	}
	drain := func(expected int) {
		b.Helper()
		for _, u := range users {
			// 群聊会记录单端入队错误，返回 nil 时仍须检查每个队列。
			if got := len(u.C); got != expected {
				b.Fatalf("user %d: queued messages = %d, want %d", u.ID, got, expected)
			}
			for range expected {
				<-u.C
			}
		}
	}

	// 计时前试发一条，确保所有模拟连接（含发送者）都实际入队。
	send()
	drain(1)

	batchSize := cap(sender.C)
	pending := 0
	for b.Loop() {
		send()
		pending++
		if pending == batchSize {
			// 每批填满队列后，暂停计时再校验和清空，避免模拟消费速度干扰结果。
			b.StopTimer()
			drain(pending)
			pending = 0
			b.StartTimer()
		}
	}
	// b.Loop 结束时计时已停止，校验最后不足一批的消息。
	drain(pending)
}
