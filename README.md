# IM System

基于 Go 的在线聊天室，支持 TCP、WebSocket 和 HTTP API，附带 Vue 3 网页。提供 JWT 登录、公聊、私聊、房间群聊和历史消息查询。Go 服务以单进程运行，MySQL 保存用户、房间和历史消息，RabbitMQ 负责房间消息与 TCP 私聊的异步写库。

作者 [Xz](https://github.com/Hifang-xz)

## Docker 快速启动

macOS 使用 Homebrew 安装 Git 和 Docker Desktop，安装后打开 Docker Desktop 完成首次设置。

```bash
brew install git && brew install --cask docker-desktop
```

```bash
git clone https://github.com/Hifang-xz/IM-system.git && ./IM-system/start.sh
```

启动后可用两个账号测试聊天。TCP 端口为 `8080`，HTTP 和 WebSocket 端口为 `8081`。网页从 CDN 加载 Vue。[打开聊天页面](http://127.0.0.1:8081/web/) · [API 与 TCP / WebSocket 命令](docs/api.md)

首次启动会生成 `.env`，并在 MySQL 数据卷初始化时执行建表脚本。在项目目录运行以下命令。

| 用途 | 命令 |
| --- | --- |
| 预览终端启动画面 | `./start.sh --preview` |
| 修改代码后重建并启动 | `./start.sh --build` |
| 查看 IM 日志 | `docker compose logs -f im` |
| 停止服务并保留数据卷 | `docker compose down` |

## 架构与消息链路

![IM System 总体架构](IM架构.png)

房间资料在 MySQL 中保留，在线成员关系记录在 Go 服务中。同账号的在线端共享入房和主动退房状态，单端断线只清理当前连接。账号全部离线后，再登录需要重新入房。房间和私聊历史支持游标分页。[聊天室规则与历史接口](docs/api.md)

| 消息类型 | 事务 ID 发送链路 |
| --- | --- |
| 公聊 | Go 进程内判重后进入广播队列，向在线连接投递 |
| 房间消息、TCP 私聊 | RabbitMQ 确认发布后由消费者写 MySQL，首次写入成功才尝试实时推送，消费处理成功后 ACK |
| 网页私聊 | HTTP PUT 直接写 MySQL，首次写入尝试实时推送，重试返回原消息 |

总架构图和慢连接图中的「发布确认后推送」对应兼容的 `room` 和 `to` 命令。上表和事务 ID 图展示 `send` 命令及网页私聊的流程。[发送与重试协议](docs/api.md#tcp--websocket-命令)

## 关键设计

### 慢连接隔离

每条连接有独立写协程和容量为 100 的发送队列。队列满时拒绝本次投递，持续拥塞 5 秒关闭该连接。[千连接实验方法与结果](tools/wsstudy/README.md)

<details>
<summary>查看消息链路与慢连接图</summary>

![独立发送队列和慢连接隔离](慢连接.png)

</details>

### 发送重试与幂等

首次发送生成事务 ID，结果不确定时复用原 ID 重试。公聊依赖本进程的有界缓存，记录最多保留 5 分钟。房间和私聊用 MySQL 的 `message_id` 唯一索引判重。RabbitMQ 的发布确认表示代理已接收消息，实时投递由 Go 服务另行尝试。

<details>
<summary>查看事务 ID 流程图</summary>

![公聊、房间消息和私聊的事务 ID 处理](事物ID.png)

</details>

### MySQL 临时故障与恢复

消费者遇到临时写库错误时，在 15 秒内重试。超时后关闭消费者连接，让未 ACK 的消息回到 RabbitMQ 队列。服务每隔 5 秒探测 MySQL，恢复后重新消费。故障期间已有连接和公聊继续工作，新的 MQ 消息暂缓接收。

<details>
<summary>查看写库故障恢复图</summary>

![MySQL 写库重试、队列保留与消费恢复](MySql故障.png)

</details>

### 房间成员快照

广播在读锁内把会话指针复制到独立切片，解锁后逐个投递。已经取完快照的消息仍可能发给刚退房的在线连接。后续广播会重新读取成员。

<details>
<summary>查看广播与退房的并发时序</summary>

![房间广播取快照后与主动退房并发](快照.png)

</details>

## 性能验证

### 1000 个会话队列的广播基准

一个发送端每轮向同房间的 1000 个模拟会话投递一条消息，包含发送端自己的会话。测试逐个检查入队数量，校验和清空队列在计时之外完成。计时衡量 Go 进程内的群发入队成本。

```bash
go test ./server -run '^$' -bench '^BenchmarkBroadcastMessage$' -benchmem -count=3
```

本机 Apple M4、Go 1.27.2，三次分别为 37.26、37.38 和 35.93 微秒/轮。[广播基准代码](server/message_benchmark_test.go)

### 真实 WebSocket 慢连接实验

脚本启动独立的 IM、MySQL 和 RabbitMQ，客户端通过 WebSocket 登录、入房和收消息。参数是连接总数，包含发送端。两轮分别让所有连接正常读取和让一个连接停止读取。[实验方法与逐端结果](tools/wsstudy/README.md)

```bash
./tools/wsstudy/run.sh 1000
```

1000 条真实连接的本机实测中，全部正常读取时，999 个接收端各收齐 800 条。停读轮中，998 个仍在读取的接收端有 993 个收齐，另外 5 个出现 EOF，该轮校验失败。[千连接原始输出](tools/wsstudy/results-1000.txt)

## 本地开发与测试

<details>
<summary>使用本机 Go、MySQL 和 RabbitMQ 启动</summary>

需要 Go 1.26.3 或更高版本、MySQL 8 和支持 quorum 队列的 RabbitMQ。启动本地 MySQL 和 RabbitMQ 后，首次运行前按顺序建表。命令使用默认的本机 `root` 空密码配置。

```bash
mysql -u root -e 'CREATE DATABASE IF NOT EXISTS im_system CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;'
mysql -u root im_system < migrations/001_create_users.sql
mysql -u root im_system < migrations/002_create_rooms.sql
mysql -u root im_system < migrations/003_create_messages.sql
```

```bash
export JWT_SECRET="$(openssl rand -hex 32)"
export RABBITMQ_URL='amqp://guest:guest@127.0.0.1:5672/'
go run ./cmd/server
```

需要调整 MySQL 连接时，可设置 `MYSQL_HOST`、`MYSQL_USER`、`MYSQL_PASSWORD` 和 `MYSQL_DATABASE`。重新生成 `JWT_SECRET` 后需要重新登录。[服务配置](internal/config/config.go)

</details>

```bash
go test ./...
go test -race ./...
RABBITMQ_TEST_URL='amqp://guest:guest@127.0.0.1:5672/' go test ./server -run '^TestChatMQPersistence$' -v
```

数据库测试使用本机 `127.0.0.1:3306/im_system` 的 `root` 空密码配置，需要先建表。MQ 集成测试还需要本机 RabbitMQ。

## 目录与许可证

- `cmd/server` 服务入口与消息消费者
- `gateway`、`server`、`user` WebSocket 网关、聊天逻辑和会话管理
- `internal` API、认证、消息队列与数据库访问
- `web`、`migrations`、`tools/wsstudy` 网页、建表脚本与慢连接实验

[MIT](LICENSE)
