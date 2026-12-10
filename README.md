# IM System

基于 Go 的即时通信项目，支持 TCP、WebSocket 和 HTTP API，附带 Vue 3 网页聊天界面。

作者 [Xz](https://github.com/Hi-Xz-dev)

项目定位为在线聊天室：任意端加入或主动退房，同步同账号所有在线端；新端登录继承其他在线端的房间。单端断线不影响其他端，所有端离线后不保留成员身份，再登录需要重新加入。房间无人时保留，服务器启动时从数据库加载房间资料；暂不设置房主，也不保存永久成员关系。

每个连接有独立的发送队列，最多缓存 100 条消息。队列满时拒绝本次投递，持续拥塞 5 秒则关闭该连接。

## 功能

- 用户注册、登录与 JWT 认证
- 公聊、私聊、房间创建与群聊
- 同账号多端在线、在线用户查询与昵称修改
- MySQL 用户、房间和消息持久化，以及聊天历史查询

## 目录结构

```text
cmd/server/       服务启动入口
gateway/         WebSocket 网关
internal/         认证、配置、连接、协议、HTTP 接口、业务服务和数据库访问
server/           聊天核心、用户会话、房间管理和消息分发
user/             用户会话模型与消息发送队列
room/             房间模型
migrations/       数据库建表脚本
web/              网页聊天界面
docs/            HTTP 接口和通信命令说明
```

## Docker 一键启动

### 1. 安装 Git 和 Docker

macOS 用户可通过 [Homebrew](https://brew.sh/) 安装。Docker Desktop 自带 Compose。

```bash
brew install git && brew install --cask docker-desktop
```

安装后打开 Docker Desktop，完成首次设置。

### 2. 下载并启动 IM System

```bash
git clone https://github.com/Hi-Xz-dev/IM-system.git && ./IM-system/start.sh
```

启动成功后，打开 [聊天页面](http://127.0.0.1:8081/web/)。Go 服务、MySQL 和 RabbitMQ 由 Docker Compose 启动。

在项目目录运行 `./start.sh --preview` 可以预览终端启动画面。

脚本首次运行自动生成 `.env`，后续启动沿用同一份密钥和密码。在已下载的 `IM-system` 目录中运行 `./start.sh` 即可再次启动。Docker Desktop 关闭时会尝试自动启动它。使用独立 Docker Engine 时，需确保当前用户能连接引擎。

首次运行会构建镜像，之后沿用本地镜像。修改代码后，运行 `./start.sh --build` 更新镜像并启动。

Go 程序与网页资源打入同一镜像，MySQL 和 RabbitMQ 各自运行在独立容器。HTTP/WebSocket 使用本机 8081，原始 TCP 使用本机 8080；MySQL 和 RabbitMQ 通过 Compose 内部网络访问。

MySQL 的数据卷首次初始化时会自动执行 `migrations/` 下的 SQL。两项依赖通过健康检查后，Compose 才启动 IM 服务。运行 `docker compose logs -f im` 查看日志。[Docker Compose 启动顺序](https://docs.docker.com/compose/how-tos/startup-order/)

在启动时使用的项目目录中运行以下命令，停止服务并保留数据库和队列数据。如果启动时设置了 `COMPOSE_PROJECT_NAME`，关闭时也要使用同一个名字。

```bash
docker compose down
```

单独构建 Go 服务镜像可执行 `docker build -t im-system:local .`。需要手动配置时可参考 `.env.example`。

## 本机直接运行

准备 Go 1.26.3 或更高版本（见 `go.mod`）、MySQL 8 和 RabbitMQ（支持 quorum 队列）。以下命令均在项目根目录执行。

1. 创建数据库并按顺序导入表结构（已有表时无需重复执行）：

   ```bash
   mysql -u root -p -e "CREATE DATABASE IF NOT EXISTS im_system CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;"
   mysql -u root -p im_system < migrations/001_create_users.sql
   mysql -u root -p im_system < migrations/002_create_rooms.sql
   mysql -u root -p im_system < migrations/003_create_messages.sql
   ```

2. 默认使用 `root`、空密码连接本地 MySQL。需要调整时可设置 `MYSQL_HOST`、`MYSQL_USER`、`MYSQL_PASSWORD` 和 `MYSQL_DATABASE`。TCP 和 HTTP 的监听地址可分别通过 `TCP_HOST` 和 `HTTP_HOST` 调整。JWT 密钥通过环境变量 `JWT_SECRET` 提供，至少 32 字节。使用 `openssl rand -hex 32` 生成随机密钥后，在启动服务的终端设置 `export JWT_SECRET='<替换为生成的随机密钥>'`。更换密钥后，旧 Token 将无法验证。

   其余默认配置如下：

   | 配置 | 默认值 |
   | --- | --- |
   | TCP 地址 | `127.0.0.1:8080` |
   | HTTP / WebSocket 地址 | `127.0.0.1:8081` |
   | MySQL 地址 | `127.0.0.1:3306` |
   | 数据库 | `im_system` |
   | 数据库账号 / 密码 | `root` / 空密码 |

3. 启动 RabbitMQ，设置连接地址后启动 Go 服务（本地 Homebrew 安装可使用 `brew services start rabbitmq`）：

   ```bash
   go mod download
   export RABBITMQ_URL='amqp://guest:guest@127.0.0.1:5672/'
   go run ./cmd/server
   ```

4. 打开 [聊天页面](http://localhost:8081/web/)，注册并登录。可用两个标签页登录不同账号测试聊天。页面从 CDN 加载 Vue，需要联网。

## 消息处理与故障恢复

网页私聊写入 MySQL 后确认发送。发送结果未知时可用同一个事务 ID 重试。打开私聊或重连后，网页会从历史补拉，并按消息 ID 去重。房间消息和旧 `to` 私聊命令先进入 RabbitMQ，消费者写库成功后再确认消费。

运行时检测到 MySQL 连接故障或写库超时后，已有连接和公聊继续可用，新的 RabbitMQ 消息暂停接收。消费者先在 15 秒内重试写库，超时后让未确认的消息留在队列中，每隔 5 秒探测 MySQL，恢复后自动继续消费。

## 测试

```bash
go test ./...
go test -race ./...
```

可选的真实 MQ 集成测试使用专属临时队列，验证聊天发送、消费、幂等落库和 ACK，结束时删除测试队列与记录：

```bash
RABBITMQ_TEST_URL='amqp://guest:guest@127.0.0.1:5672/' go test ./server -run '^TestChatMQPersistence$' -v
```

认证和消息仓储测试需要本地 MySQL，使用 `root` 空密码连接 `127.0.0.1:3306/im_system`，并需要提前建表；这些测试会写入并清理测试数据。

接口路径和 TCP / WebSocket 命令见 [接口与协议说明](docs/api.md)。

### WebSocket 慢连接实验

启动 Docker 后，在项目根目录运行以下命令，对比 100 个连接全部正常读取和其中一个连接停读时的消息实收率与延迟。[实验说明与结果](tools/wsstudy/README.md)

```bash
./tools/wsstudy/run.sh 100
```

## 许可证

[MIT](LICENSE)
