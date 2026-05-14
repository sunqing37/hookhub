# hookhub

**Webhook 网关**：把多种来源的通知（Bugly 崩溃、以后可接 GitHub Actions、Sentry、Alertmanager…）统一汇集，按各自的业务规则路由到通知后端（**当前只接了飞书自定义机器人**；架构上预留了钉钉 / 企业微信 / Slack 等扩展位）。Go 实现（Gin + 自研 slog handler），单文件 14MB 静态二进制，systemd + nginx 一条命令部署。

数据流：

```
inbound:  Bugly / GitHub / Sentry / ...   →   hookhub source
                                                   │
                                                   │  source 自定义规则
                                                   ▼
outbound: 飞书 / 钉钉(WIP) / 企业微信(WIP) / ...
```

## 现状一览

### 已接入的 source（入口侧）

| Source | HTTP 入口 | 描述 |
|---|---|---|
| **Bugly** | `POST /webhook/bugly` | 接腾讯 Bugly 崩溃 webhook，按 `eventContent.platformId`（1=Android / 2=iOS）路由到对应群机器人，超过阈值发红色告警卡片 |

### 已接入的 notifier 后端（出口侧）

| Notifier | 实现位置 | 当前用于 |
|---|---|---|
| **飞书** Lark/Feishu 自定义机器人 | `internal/notifier/feishu/` | Bugly source 路由到 Android/iOS 群 |

> 加新 source 或新 notifier 后端，都是**纯增量**改动（不碰 server/、webhook/source.go、main.go 主流程）。详见下文 "如何加新 source" / "如何加新 notifier 后端"。

## 整体概览

```
                            +---------------------+
                            | 上游 Webhook 来源    |
                            | Bugly / GitHub / ... |
                            +----------+----------+
                                       |
                              HTTPS POST JSON
                                       |
                                       v
+---------------------+        +-------+--------+        +------------------------+
|     Nginx (443)     | ---->  | hookhub (8080) | ---->  | 通知后端                |
|  TLS 终止 + 限流     |        |  Gin + slog    |        |  飞书 (已实现)          |
+---------------------+        +-------+--------+        |  钉钉 / 企业微信 (待加)  |
                                       |                 +------------------------+
                                       v
                            +---------------------+
                            |   日志（stdout + 滚动 |
                            |   文件 + journald）   |
                            +---------------------+
```

- **入口**：每个 source 占用 `/webhook/<source-name>`，全部走同一份 Gin engine + slog 中间件 + recovery。
- **出口**：通知后端按 `internal/notifier/<backend>/` 分包；当前实现了 `feishu/`，要加 `dingtalk/`、`wechat/`、`slack/` 是平行扩展。
- **`GET /` / `GET /ping`**：健康检查。
- **签名校验**（每个 source / 后端自己实现）：当前飞书后端支持[签名校验](https://open.feishu.cn/document/client-docs/bot-v3/add-custom-bot?lang=zh-CN#3c6592d6) `HmacSHA256("$timestamp\n$secret", "")` → Base64。
- **日志**：`[date] [level] [tag] msg key=value`，文件滚动按日期 + 单日按大小切片 + 过期自动清理，所有路径走环境变量。
- **优雅关闭**：SIGINT/SIGTERM → 5 秒优雅退出 → systemd 给 10 秒缓冲。

## 目录结构

```
hookhub/
├── main.go                        # 入口：加载通用配置 → 装配各 source → 启动 HTTP
├── go.mod                         # module hookhub
├── go.sum
├── .env.example                   # 配置模板
├── .air.toml                      # air 热重载
├── internal/
│   ├── config/                    # 通用配置：Server.Port + Log.* （HOOKHUB_*）
│   ├── logger/                    # FormattedHandler + RotatingWriter
│   ├── server/                    # Gin engine + slog 中间件（路由按 sources 自动挂载）
│   ├── notifier/                  # 出口侧：按通知后端分子包
│   │   └── feishu/                # 飞书 client（SendCard）+ Sign；未来同级可加 dingtalk/, wechat/, slack/
│   └── webhook/                   # 入口侧：按 webhook 来源分子包
│       ├── source.go              # Source 接口（Name / Method / Handle）
│       └── bugly/                 # 第一个 source 实现，可作模板复制
│           ├── config.go          # BUGLY_* env 变量加载
│           ├── platform.go        # Android / iOS 路由
│           ├── model.go           # Bugly payload 数据结构
│           ├── evaluator.go       # 阈值判定
│           ├── card.go            # 渲染目标后端的消息体（当前是飞书卡片，多后端时按需要拆）
│           └── source.go          # 实现 webhook.Source
├── scripts/                       # 本地构建 + 生产部署
│   ├── build.py                   # 跨平台运行 / 测试 / 打包
│   ├── deploy.py                  # 远程部署助手（init / deploy / trust-host / rollback …）
│   ├── deploy.conf.example
│   ├── hookhub.service            # systemd unit 模板（@@占位符@@ 由 init 渲染）
│   └── nginx.conf.example         # 反向代理 + TLS + 限流模板
├── tmp/                           # air 构建中间产物（git-ignored）
└── target/                        # build.py / deploy.py 产物（git-ignored）
    ├── hookhub[.exe]              # 当前平台二进制
    └── dist/<goos>-<goarch>/hookhub[.exe]   # 全平台静态发布包
```

## 如何加新 source（入口侧）

整个流程是**纯增量**的，不需要碰 `server/`、`webhook/source.go` 或 `main.go` 已有代码。以接 GitHub Actions 为例：

1. **`internal/webhook/github/`** 复制 `bugly/` 目录改一份：
   - `config.go` —— 定义 `GITHUB_*` 环境变量与 `LoadConfig`
   - `model.go` —— GitHub Actions webhook 的 JSON 结构
   - `evaluator.go` —— 业务规则（哪些 workflow 失败要发通知）
   - `card.go` —— 渲染目标后端的消息体（要发飞书就构造飞书卡片，要发钉钉就构造钉钉 Markdown）
   - `source.go` —— 实现 `webhook.Source` 接口（`Name() = "github"`）

2. **`main.go`** append 一行：
   ```go
   githubCfg, _ := github.LoadConfig(nil)
   sources = append(sources, github.NewSource(githubCfg, feishuClient, log.With("tag", "github")))
   ```

3. **`scripts/nginx.conf.example`** 复制 `/webhook/bugly` 那段 location，把路径改成 `/webhook/github` 即可。

新 source 自动出现在 `POST /webhook/github`，进入相同的 access log / recovery / 限流策略。

## 如何加新 notifier 后端（出口侧）

目前出口只有飞书。加钉钉、企业微信、Slack 等是平行扩展：

1. **`internal/notifier/dingtalk/`** 仿照 `feishu/` 新建子包：
   ```go
   // internal/notifier/dingtalk/dingtalk.go
   type Client struct { /* http, log, ... */ }
   type Target struct { URL, Secret, Name string }   // 钉钉的 access_token + sign
   func (c *Client) SendMarkdown(ctx, target, title, md string) (bool, error) { ... }
   ```
   各后端自己决定 `Send*` 方法的形态（飞书走 `SendCard(map[string]any)`、钉钉常用 `SendMarkdown(title, md)`、Slack 是 `SendBlocks([]Block)`），不强行抽统一接口。

2. **每个 source 自己决定要往哪些后端发**。例如 Bugly source 想同时发飞书 + 钉钉：
   - `bugly/source.go` 接收两个 sender：`feishuClient`、`dingClient`
   - 在 `Handle` 里分别构造各自的消息体并发出（建议并发用 `errgroup`）
   - 配置上加 `BUGLY_DINGTALK_WEBHOOK` / `BUGLY_DINGTALK_SECRET` 等可选项

3. 如果你确实希望"一段业务代码 → 多种后端"完全解耦，再做一次抽象：把 `bugly/card.go` 里的领域消息（title / fields / severity / extra_url）变成中性结构 `notifier.Message`，然后每个后端 client 接收 `notifier.Message` 渲染成自家格式。**这一步不要现在做**，等真有第二个后端落地、需求稳定后再抽，避免过度设计。

> 设计哲学：每个 source 当前选定自己的目标后端组合（直接 import 用具体 client），不强加统一 `Notifier` 接口。这样 `card.go` 里的"领域消息 → 后端 payload"映射是显式、可读的；要新增后端时也不会牵动已有 source 的实现。

## 配置（环境变量）

环境变量分两层：**框架级**（所有 source 共享）+ **源级**（每个 source 用自己的前缀）。

### 框架级 (`HOOKHUB_*`)

| 变量 | 必填 | 默认 | 说明 |
|---|---|---|---|
| `PORT` | 否 | `8080` | HTTP 监听端口 |
| `HOOKHUB_LOG_DATE_FORMAT` | 否 | `yyyy-MM-dd HH:mm:ss` | 日志时间戳格式（支持 `yyyy/MM/dd`、`HH:mm:ss`、`SSS` 等 token） |
| `HOOKHUB_LOG_DIR` | 否 | -（不写文件） | 日志目录；设置后同时写 stdout + 滚动文件。**生产环境由 systemd 注入，不要在 .env 写** |
| `HOOKHUB_LOG_MAX_SIZE_MB` | 否 | `10` | 单文件大小上限，超过即按 `.log.1 / .log.2 / ...` 轮转 |
| `HOOKHUB_LOG_MAX_DAYS` | 否 | `7` | 日志保留天数，更早的自动清理 |
| `GIN_MODE` | 否 | `release` | Gin 模式：`debug` / `release` / `test` |

### Source: Bugly (`BUGLY_*`)

| 变量 | 必填 | 默认 | 说明 |
|---|---|---|---|
| `BUGLY_FEISHU_ANDROID_WEBHOOK` | 是 | - | Android 群机器人 webhook URL |
| `BUGLY_FEISHU_IOS_WEBHOOK` | 是 | - | iOS 群机器人 webhook URL |
| `BUGLY_FEISHU_ANDROID_SECRET` | 否 | - | Android 机器人启用签名校验时填 |
| `BUGLY_FEISHU_IOS_SECRET` | 否 | - | iOS 机器人启用签名校验时填 |
| `BUGLY_THRESHOLD_CRASH_USER` | 否 | `10` | 崩溃用户数告警阈值 |
| `BUGLY_THRESHOLD_CRASH_COUNT` | 否 | `50` | 崩溃次数告警阈值 |

## 本地开发

```bash
cp .env.example .env
# 编辑 .env，填入真实 webhook URL（必要时填 secret）

# 运行（自动加载 .env）
python scripts/build.py --env-file .env run

# 热重载（保存 .go 自动重编重启）
#   首次需安装 air：go install github.com/air-verse/air@latest
python scripts/build.py --env-file .env dev

# 跑测试 / fmt / vet / tidy
python scripts/build.py test
python scripts/build.py fmt
python scripts/build.py vet
python scripts/build.py tidy

# 打包所有平台二进制
#   target/dist/{linux,windows,darwin}-{amd64,arm64}/hookhub[.exe]
#   全部 CGO_ENABLED=0 + -trimpath + -ldflags="-s -w"，静态链接
#   同时把当前平台拷贝到 target/hookhub[.exe]
python scripts/build.py build
python scripts/build.py build --current     # 仅当前平台（快）
python scripts/build.py build --debug       # 保留调试符号

# 一键流水线：clean -> tidy -> fmt -> vet -> test -> build
python scripts/build.py all
```

不想用 `scripts/build.py` 也可以直接 `go` 命令：

```bash
go run .
go test ./...
go build -o target/hookhub .
```

## 生产部署

部署到任意带 systemd 的 Linux（Ubuntu / Debian / RHEL），通过 `scripts/deploy.py` 在本机一条命令完成「交叉编译 → ssh 上传 → 创建系统用户 → 渲染 systemd unit → 启动 → 健康检查」。前置 Nginx 做 TLS 终止与限流。

### 0. 部署前提

**服务器端**：
- 一台 Linux 主机，能 ssh 登录，登录用户拥有**免密 sudo**（`echo 'USER ALL=(ALL) NOPASSWD:ALL' | sudo tee /etc/sudoers.d/USER`）。
- 已解析好的域名（用于 webhook URL + TLS 证书）。

**本机**：
- Python 3.8+（部署脚本零三方依赖）
- Go 工具链（交叉编译，默认 `linux/amd64`）
- `ssh` / `scp`（Windows 10+ 自带 OpenSSH 即可）

### 1. 准备配置

```bash
# 部署配置：远程主机 / 目录 / 服务名
cp scripts/deploy.conf.example scripts/deploy.conf
$EDITOR scripts/deploy.conf          # 至少填 DEPLOY_SSH_HOST / DEPLOY_SSH_USER / DEPLOY_SSH_KEY

# 生产环境变量：各 source 的目标 webhook / secret / 阈值
cp .env.example .env.production
$EDITOR .env.production              # 不要在这里设置 HOOKHUB_LOG_DIR，systemd 会注入
```

`deploy.conf` 关键默认值：

| 键 | 默认 | 含义 |
|---|---|---|
| `DEPLOY_SSH_HOST` / `DEPLOY_SSH_USER` | — | 必填 |
| `DEPLOY_SSH_PORT` | `22` |  |
| `DEPLOY_SSH_KEY` | -（默认 key / agent） | 指定私钥时填路径，支持 `~` |
| `DEPLOY_REMOTE_DIR` | `/opt/myapp/hookhub` | 应用目录，结构 `bin/hookhub` + `.env` |
| `DEPLOY_LOG_DIR` | `/var/log/myapp/hookhub` | 日志目录，systemd 注入到 `HOOKHUB_LOG_DIR` |
| `DEPLOY_SERVICE_USER` | `hookhub` | 进程运行的系统用户（脚本自动创建） |
| `DEPLOY_SERVICE_NAME` | `hookhub` | systemd unit 名 → `/etc/systemd/system/hookhub.service` |
| `DEPLOY_GOOS` / `DEPLOY_GOARCH` | `linux` / `amd64` | 交叉编译目标 |
| `DEPLOY_ENV_FILE` | `.env.production` | 上传到远端 `<DEPLOY_REMOTE_DIR>/.env` 的文件 |

### 2. 首次部署：`init` + `deploy`

```bash
python scripts/deploy.py init       # 建系统用户 → 建目录 → 装 systemd unit → 上传 .env
python scripts/deploy.py deploy     # test + build + 上传 + restart
```

> **关于第一次连接的 host key**：脚本所有 ssh/scp 都带 `StrictHostKeyChecking=accept-new`，第一次连陌生主机会自动接受并写入 `~/.ssh/known_hosts`；已知主机的指纹后续若变化会严格拒绝（防 MITM）。
>
> 想"先核对指纹再接受"的严谨流程，跑：
> ```bash
> python scripts/deploy.py trust-host          # 接受并打印指纹供肉眼核对
> python scripts/deploy.py trust-host --force  # 服务器重装导致指纹改变时刷新
> ```

`deploy` 实际做的事：

1. 检查 ssh + sudo
2. **本机 `go test ./...` 预检** —— 失败拒绝部署（紧急修复用 `--no-tests` 跳过）
3. 交叉编译：复用 `scripts/build.py` 的 `build_one()`，确保本地包和生产包的 build flag 100% 一致
4. `scp` 到 `/tmp/hookhub.new`
5. 远端备份当前 `bin/hookhub` → `bin/hookhub.prev` → 用新二进制覆盖 → `systemctl restart` → 1s 后 `is-active` 健康检查，失败回显 30 行 journald 并非零退出

### 3. systemd unit 安全加固

`scripts/hookhub.service` 模板：

- 最小特权运行（专属系统用户，非 root）
- `ProtectSystem=strict` + `ProtectHome=true` + `PrivateTmp=true`：整盘只读，仅 `ReadWritePaths=${DEPLOY_LOG_DIR}` 放开日志
- `NoNewPrivileges` / `RestrictSUIDSGID` / `ProtectKernel*` / `LockPersonality`
- `KillSignal=SIGTERM` + `TimeoutStopSec=10s`：配合 main.go 5s 优雅关闭
- `Restart=on-failure` + 速率限制：60s 内 5 次失败后停止，防 crash loop
- `Environment=HOOKHUB_LOG_DIR=<远端日志目录>`：**覆盖** `.env` 中可能的同名值，对齐 `ReadWritePaths`

### 4. Nginx 反代 + HTTPS + 限流

`scripts/nginx.conf.example` 一份可直接抄上线的配置：80→443 跳转、TLS、HSTS、限流（10 r/s，burst 20）、白名单路由（其余 404）。

```bash
# 1) 装 nginx + certbot
sudo apt update && sudo apt install -y nginx certbot

# 2) DNS：把域名 A 记录解析到服务器公网 IP

# 3) 防火墙
sudo ufw allow 80,443/tcp

# 4) 签证书
sudo systemctl stop nginx
sudo certbot certonly --standalone -d your.domain.com \
     -m you@example.com --agree-tos --no-eff-email -n

# 5) 安装配置
sudo cp scripts/nginx.conf.example /etc/nginx/sites-available/hookhub
sudo sed -i 's/hookhub\.example\.com/your.domain.com/g' /etc/nginx/sites-available/hookhub
sudo ln -sf /etc/nginx/sites-available/hookhub /etc/nginx/sites-enabled/hookhub
sudo rm -f /etc/nginx/sites-enabled/default
sudo mkdir -p /var/www/letsencrypt
sudo nginx -t && sudo systemctl start nginx && sudo systemctl reload nginx

# 6) 验证
curl -i https://your.domain.com/          # 200 + JSON
curl -i https://your.domain.com/ping      # 200 + {"message":"pong"}
curl -i https://your.domain.com/wp-admin  # 404，白名单挡掉

# 7) 续期烟雾测试
sudo certbot renew --dry-run

# 8) 到 Bugly 后台填 webhook 地址：
#    https://your.domain.com/webhook/bugly
```

### 5. 日常运维

```bash
python scripts/deploy.py deploy              # 日常迭代：test + build + 上传 + restart
python scripts/deploy.py deploy --no-tests   # 紧急修复跳过测试（不推荐）
python scripts/deploy.py rollback            # 回滚：bin/hookhub.prev → bin/hookhub + restart
python scripts/deploy.py config              # 只改了 .env.production，单独推 .env + restart
python scripts/deploy.py test                # 仅本地预检（go test ./...）
python scripts/deploy.py build               # 仅本地交叉编译
python scripts/deploy.py trust-host          # （可选）预先接受 host key
python scripts/deploy.py logs                # journalctl -fu hookhub（Ctrl+C 退出）
python scripts/deploy.py status              # systemctl status
python scripts/deploy.py restart             # / start / stop
python scripts/deploy.py help                # 列出所有子命令 + 当前生效配置
```

## 从旧版 bugly 迁移到 hookhub

如果你之前部署过本工程的旧版（module/二进制都叫 `bugly`），现在重命名为 hookhub 之后需要在服务器上做一次性切换。**注意 Bugly 后台的 webhook 路由 `/webhook/bugly` 是 source 的 path，不需要改**——只是网关进程本身换了名字。

### 一次性清理 + 重装

在服务器上跑：

```bash
# 1) 停掉并卸载旧服务
sudo systemctl stop bugly
sudo systemctl disable bugly
sudo rm -f /etc/systemd/system/bugly.service
sudo systemctl daemon-reload

# 2) 旧目录可保留作为应急备份（建议保留几天再删）
sudo mv /opt/myapp/bugly  /opt/myapp/bugly.legacy.$(date +%Y%m%d)
sudo mv /var/log/myapp/bugly  /var/log/myapp/bugly.legacy.$(date +%Y%m%d)
```

然后回到本机：

```bash
# 3) 本机已经更新了 scripts/deploy.conf 中的目录/用户名为 hookhub
#    确认一下
grep -E "DEPLOY_(REMOTE_DIR|LOG_DIR|SERVICE_)" scripts/deploy.conf

# 4) 跑 init + deploy
python scripts/deploy.py init
python scripts/deploy.py deploy
```

如果 nginx 已经在生产，**nginx 的 sites-enabled/bugly 也建议改名为 hookhub** 保持工程一致：

```bash
sudo mv /etc/nginx/sites-available/bugly /etc/nginx/sites-available/hookhub
sudo rm -f /etc/nginx/sites-enabled/bugly
sudo ln -sf /etc/nginx/sites-available/hookhub /etc/nginx/sites-enabled/hookhub
# 文件内部 upstream / log 路径用 `scripts/nginx.conf.example` 的最新模板替换
sudo nginx -t && sudo systemctl reload nginx
```

## 联调示例

```bash
curl -X POST http://localhost:8080/webhook/bugly \
  -H "Content-Type: application/json" \
  -d '{
    "eventType":"newCrash","timestamp":1700000000,"isEncrypt":0,"signature":"",
    "eventContent":{
      "appId":"test","platformId":1,"appName":"DemoApp","date":"2026-05-07",
      "appUrl":"https://bugly.example/app",
      "datas":[{"accessUser":100,"crashCount":99,"crashUser":50,"version":"1.0.0","url":""}]
    }
  }'
```

期望日志（注意每条都带 `[tag=...]` 区分模块）：

```
[2026-05-09 16:39:00] [INFO] [bugly]   event=received platformId=1 platform=ANDROID hitCount=1 ...
[2026-05-09 16:39:00] [INFO] [feishu]  event=feishu_send target=ANDROID signed=true status=ok httpStatus=200
[2026-05-09 16:39:00] [INFO] [http]    event=request method=POST path=/webhook/bugly status=200 durationMs=12 clientIp=127.0.0.1
```

把 `platformId` 改 `2` 即可走 iOS 通道。
