package httpserver

import (
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"IM-system/internal/connection"
	"IM-system/internal/logger"
	"IM-system/internal/message"
	"IM-system/server"

	"github.com/gin-gonic/gin"
)

var privateTransactionIDPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

func (h *Handler) SendPrivateTransaction(c *gin.Context) {
	senderID, ok := getUserID(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, Fail("请先登录"))
		return
	}
	targetID, err := strconv.ParseInt(c.Param("user"), 10, 64)
	transactionID := c.Param("transaction")
	if err != nil || targetID <= 0 || !privateTransactionIDPattern.MatchString(transactionID) {
		c.JSON(http.StatusBadRequest, Fail("无效的用户或事务 ID"))
		return
	}
	// JSON can expand each escaped byte to six bytes.
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 6*connection.MaxMessageBytes+512)
	var input struct {
		Content string `json:"content"`
	}
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, Fail("无效的消息内容"))
		return
	}
	input.Content = strings.TrimSpace(input.Content)
	// MySQL TEXT is limited to 65535 bytes.
	if input.Content == "" || len(input.Content) >= connection.MaxMessageBytes {
		c.JSON(http.StatusBadRequest, Fail("消息为空或过长"))
		return
	}

	msg, err := h.server.SendPrivateTransaction(c.Request.Context(), senderID, targetID, transactionID, input.Content)
	switch {
	case err == nil:
		c.JSON(http.StatusOK, OK(msg))
	case errors.Is(err, message.ErrMessageIDConflict):
		c.JSON(http.StatusConflict, Fail("事务 ID 已用于另一条消息"))
	case errors.Is(err, server.ErrPrivateRecipientNotFound):
		c.JSON(http.StatusNotFound, Fail("找不到接收者"))
	default:
		logger.Log.Error("accept private message failed", "sender_id", senderID, "error", err)
		c.JSON(http.StatusServiceUnavailable, Fail("暂未确认发送结果"))
	}
}
