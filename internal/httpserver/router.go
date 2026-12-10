package httpserver

import (
	"IM-system/gateway/ws"
	"IM-system/internal/auth"
	"IM-system/internal/message"
	"IM-system/internal/middleware"
	"IM-system/internal/repository"
	"IM-system/server"

	"github.com/gin-gonic/gin"
)

func RegisterRoutes(
	r *gin.Engine,
	s *server.Server,
	authService *auth.Service,
	gateway *ws.Gateway,
	authMiddleware *middleware.AuthMiddleware,
	roomRepo *repository.RoomRepository,
	messageService *message.MessageService,
) {
	h := NewHandler(s, authService, roomRepo, messageService)
	//r.Use(RequestLogger())//配置整个 Gin Engine
	r.POST("/register", h.Register)
	r.POST("/login", h.Login)
	r.GET("/ping", h.Ping) //注册路由

	r.GET("/ws", gateway.Handler)

	//需要登录接口
	api := r.Group("/api")

	api.Use(
		authMiddleware.Handler(),
	)
	api.GET("/rooms", h.Rooms)
	api.GET("/me/rooms", h.UserRooms)
	api.GET("/online-users", h.OnlineUsers)
	api.GET("/rooms/:room/history", h.RoomHistory)
	api.GET("/private/:user/history", h.PrivateHistory)
	api.PUT("/private/:user/messages/:transaction", h.SendPrivateTransaction)

	api.POST("/rooms", h.CreateRoom)
	api.PUT("/me/nickname", h.Rename)
	api.GET("/rooms/:room/members", h.Members)
	api.POST("/rooms/:room/membership", h.Join)
	api.DELETE("/rooms/:room/membership", h.Leave)

	// 兼容旧客户端，操作对象仍由 JWT 决定。
	api.GET("/users/:user/rooms", h.UserRooms)
	api.PUT("/user/:user", h.Rename)
	api.POST("/rooms/:room/members/:user", h.Join)
	api.DELETE("/rooms/:room/members/:user", h.Leave)

}
