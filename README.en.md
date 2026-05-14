# hookhub

[简体中文](README.md) · **English**

**Webhook gateway**: aggregate inbound webhook events from many sources (Bugly today; GitHub / Sentry / Alertmanager next) and route them to chat backends per each source's own business rules (**Feishu/Lark custom bots today**; DingTalk / WeChat Work / Slack reserved as extension slots). Written in Go (Gin + a hand-rolled slog handler). One 14 MB self-contained static binary, systemd + nginx deployable in a single command.

Data flow:

```
inbound:  Bugly / GitHub / Sentry / ...   →   hookhub source
                                                   │
                                                   │  per-source business rules
                                                   ▼
outbound: Feishu / DingTalk (WIP) / WeChat Work (WIP) / ...
```

## At a glance

### Inbound sources (already wired)

| Source | HTTP route | What it does |
|---|---|---|
| **Bugly** | `POST /webhook/bugly` | Tencent Bugly crash callback. Routes per `eventContent.platformId` (1 = Android, 2 = iOS) to the corresponding group bot; fires a red alert card when any threshold is crossed. |

### Outbound notifier backends (already wired)

| Notifier | Source-code location | Currently used by |
|---|---|---|
| **Feishu** (Lark) custom bot | `internal/notifier/feishu/` | Bugly source — routes to Android / iOS group bots |

> Both *adding a new source* and *adding a new notifier backend* are **drop-in** changes — no edits to `server/`, `webhook/source.go`, or `main.go`'s wiring. See *How to add a new source / notifier backend* below.

## Architecture overview

```
                            +---------------------+
                            | Inbound webhook src  |
                            | Bugly / GitHub / ... |
                            +----------+----------+
                                       |
                              HTTPS POST JSON
                                       |
                                       v
+---------------------+        +-------+--------+        +-------------------------+
|     Nginx (443)     | ---->  | hookhub (8080) | ---->  | Notifier backends        |
|  TLS + rate-limit   |        |  Gin + slog    |        |  Feishu (done)           |
+---------------------+        +-------+--------+        |  DingTalk / WeChat (TBD) |
                                       |                 +-------------------------+
                                       v
                            +---------------------+
                            |  Logs (stdout +     |
                            |  rotating file +    |
                            |  journald)          |
                            +---------------------+
```

- **Inbound**: every source owns `/webhook/<source-name>`; all share the same Gin engine + slog middleware + recovery.
- **Outbound**: each notifier backend lives under `internal/notifier/<backend>/`. Today there's only `feishu/`; adding `dingtalk/`, `wechat/`, `slack/` is parallel.
- **Health checks**: `GET /` and `GET /ping`.
- **Signing** (per-source / per-backend): the Feishu backend supports [signed custom bots](https://open.feishu.cn/document/client-docs/bot-v3/add-custom-bot?lang=en-US#3c6592d6): `HmacSHA256("${ts}\n${secret}", "")` → Base64.
- **Logs**: `[date] [level] [tag] msg key=value`. Date-named files + same-day size-sliced rotation + age-based cleanup.
- **Graceful shutdown**: SIGINT/SIGTERM → 5 s drain → systemd grants a 10 s buffer.

## Project layout

```
hookhub/
├── main.go                       # entrypoint: load config → wire sources → start HTTP
├── go.mod                        # module hookhub
├── go.sum
├── .env.example                  # config template
├── .air.toml                     # air hot reload
├── internal/
│   ├── config/                   # framework-level: Server.Port + Log.* (HOOKHUB_*)
│   ├── logger/                   # FormattedHandler + RotatingWriter
│   ├── server/                   # Gin engine + slog middleware (auto-mounts sources)
│   ├── notifier/                 # outbound: one subpackage per backend
│   │   └── feishu/               # Feishu client (SendCard) + Sign; future: dingtalk/, wechat/, slack/
│   └── webhook/                  # inbound: one subpackage per source
│       ├── source.go             # Source interface (Name / Method / Handle)
│       └── bugly/                # first source — also the template for new ones
│           ├── config.go         # BUGLY_* env loading
│           ├── platform.go      # Android / iOS routing
│           ├── model.go          # Bugly payload structs
│           ├── evaluator.go      # threshold rules
│           ├── card.go           # backend-specific message rendering
│           └── source.go         # implements webhook.Source
├── scripts/                      # local build + production deploy
│   ├── build.py                  # cross-platform run / test / package
│   ├── deploy.py                 # remote deploy helper (init / deploy / trust-host / rollback / logs / …)
│   ├── deploy.conf.example
│   ├── hookhub.service           # systemd unit template (rendered by init)
│   └── nginx.conf.example        # reverse proxy + TLS + rate-limit template
├── tmp/                          # air build cache (git-ignored)
└── target/                       # build.py / deploy.py output (git-ignored)
    ├── hookhub[.exe]             # host-platform binary
    └── dist/<goos>-<goarch>/hookhub[.exe]   # full static release matrix
```

## How to add a new source (inbound)

A new source is a **pure addition** — no edits to `server/`, `webhook/source.go`, or `main.go`'s plumbing. To wire up, say, GitHub Actions notifications:

1. **`internal/webhook/github/`** — copy `bugly/` as a starter:
   - `config.go` — define `GITHUB_*` env vars and `LoadConfig`
   - `model.go` — the GitHub Actions webhook JSON struct
   - `evaluator.go` — business rules (which workflow failures fire a notification)
   - `card.go` — render the target backend's message body (Feishu card / DingTalk markdown / Slack blocks / …)
   - `source.go` — implement `webhook.Source` (`Name() = "github"`)

2. **`main.go`** — append one line:
   ```go
   githubCfg, _ := github.LoadConfig(nil)
   sources = append(sources, github.NewSource(githubCfg, feishuClient, log.With("tag", "github")))
   ```

3. **`scripts/nginx.conf.example`** — copy the `/webhook/bugly` location, replace the path with `/webhook/github`.

The new source automatically appears at `POST /webhook/github`, joining the same access log / recovery / rate-limit policy.

## How to add a new notifier backend (outbound)

Right now the only outbound backend is Feishu. Adding DingTalk / WeChat Work / Slack is parallel:

1. **`internal/notifier/dingtalk/`** — mirror `feishu/`:
   ```go
   // internal/notifier/dingtalk/dingtalk.go
   type Client struct { /* http, log, ... */ }
   type Target struct { URL, Secret, Name string }   // access_token + sign
   func (c *Client) SendMarkdown(ctx, target, title, md string) (bool, error) { ... }
   ```
   Each backend keeps its own native API shape (Feishu uses `SendCard(map[string]any)`, DingTalk usually `SendMarkdown(title, md)`, Slack is `SendBlocks([]Block)`). **No premature abstraction into a unified `Notifier` interface.**

2. **Each source decides which backends to fan out to.** Example — Bugly wants to send to both Feishu and DingTalk:
   - `bugly/source.go` accepts two senders: `feishuClient`, `dingClient`
   - in `Handle`, render and dispatch to both (use `errgroup` for parallel dispatch)
   - add `BUGLY_DINGTALK_WEBHOOK` / `BUGLY_DINGTALK_SECRET` etc. as optional config

3. **Only when** you have at least 2–3 backends shipping and the shared shape of a notification has stabilized, lift the per-source `card.go` rendering into a neutral `notifier.Message` struct (title / fields / severity / extra_url). Don't do it earlier — premature abstraction here is the most common over-engineering trap in webhook-gateway projects.

> Design philosophy: each source picks its concrete target backends today (imports the concrete client directly). No forced top-level `Notifier` interface. This keeps each source's "domain message → backend payload" mapping explicit and readable, and adding a backend never ripples into existing sources.

## Configuration

Env vars split into two layers: **framework-level** (shared by all sources) and **source-level** (each source has its own prefix).

### Framework-level (`HOOKHUB_*`)

| Var | Required | Default | Notes |
|---|---|---|---|
| `PORT` | no | `8080` | HTTP listen port |
| `HOOKHUB_LOG_DATE_FORMAT` | no | `yyyy-MM-dd HH:mm:ss` | timestamp format; supports `yyyy/MM/dd`, `HH:mm:ss`, `SSS`, … tokens |
| `HOOKHUB_LOG_DIR` | no | — (stdout only) | log dir; when set, writes both stdout *and* rotating files. **In production this is injected by systemd — do not set it in `.env`** |
| `HOOKHUB_LOG_MAX_SIZE_MB` | no | `10` | per-file size cap; rotates into `.log.1 / .log.2 / …` |
| `HOOKHUB_LOG_MAX_DAYS` | no | `7` | retention; older files are auto-cleaned |
| `GIN_MODE` | no | `release` | `debug` / `release` / `test` |

### Source: Bugly (`BUGLY_*`)

| Var | Required | Default | Notes |
|---|---|---|---|
| `BUGLY_FEISHU_ANDROID_WEBHOOK` | **yes** | — | Android group bot webhook URL |
| `BUGLY_FEISHU_IOS_WEBHOOK` | **yes** | — | iOS group bot webhook URL |
| `BUGLY_FEISHU_ANDROID_SECRET` | no | — | required only if the Android bot has signature verification enabled |
| `BUGLY_FEISHU_IOS_SECRET` | no | — | required only if the iOS bot has signature verification enabled |
| `BUGLY_THRESHOLD_CRASH_USER` | no | `10` | crash-user count to fire an alert |
| `BUGLY_THRESHOLD_CRASH_COUNT` | no | `50` | crash-count count to fire an alert |

## Local development

```bash
cp .env.example .env
# Edit .env, fill in real webhook URLs (and secrets if your bots use signing)

# Run (auto-loads .env)
python scripts/build.py --env-file .env run

# Hot reload — save .go → rebuild + restart
#   First time: go install github.com/air-verse/air@latest
python scripts/build.py --env-file .env dev

# Tests / fmt / vet / tidy
python scripts/build.py test
python scripts/build.py fmt
python scripts/build.py vet
python scripts/build.py tidy

# Build static binaries for all targets
#   target/dist/{linux,windows,darwin}-{amd64,arm64}/hookhub[.exe]
#   CGO_ENABLED=0 + -trimpath + -ldflags="-s -w"
#   Host-matching binary is also copied to target/hookhub[.exe]
python scripts/build.py build
python scripts/build.py build --current     # host-only (faster)
python scripts/build.py build --debug       # keep debug info

# One-liner full pipeline: clean → tidy → fmt → vet → test → build
python scripts/build.py all
```

Don't want `scripts/build.py`? `go` works too:

```bash
go run .
go test ./...
go build -o target/hookhub .
```

## Production deployment

Deploys to any systemd-based Linux (Ubuntu / Debian / RHEL). One command on your laptop does: cross-compile → upload via ssh → create system user → render systemd unit → start → health check. Front with Nginx for TLS termination + rate limiting.

### 0. Prerequisites

**On the server**:
- A Linux host you can ssh to, with **passwordless sudo** for the deploy user (`echo 'USER ALL=(ALL) NOPASSWD:ALL' | sudo tee /etc/sudoers.d/USER`)
- A resolved domain (for the webhook URL and TLS cert)

**On your laptop**:
- Python 3.8+ (the deploy helper is zero-dependency)
- Go toolchain (for cross-compilation; default target `linux/amd64`)
- `ssh` / `scp` (Windows 10+ bundles OpenSSH)

### 1. Configure

```bash
# Deploy config: remote host / dir / service name
cp scripts/deploy.conf.example scripts/deploy.conf
$EDITOR scripts/deploy.conf           # at minimum DEPLOY_SSH_HOST / USER / KEY

# Production env: each source's targets + secrets + thresholds
cp .env.example .env.production
$EDITOR .env.production               # do NOT set HOOKHUB_LOG_DIR here, systemd injects it
```

Key defaults in `deploy.conf`:

| Key | Default | Meaning |
|---|---|---|
| `DEPLOY_SSH_HOST` / `DEPLOY_SSH_USER` | — | required |
| `DEPLOY_SSH_PORT` | `22` |  |
| `DEPLOY_SSH_KEY` | — (default key / agent) | path to private key; `~` expansion supported |
| `DEPLOY_REMOTE_DIR` | `/opt/myapp/hookhub` | app dir layout: `bin/hookhub` + `.env` |
| `DEPLOY_LOG_DIR` | `/var/log/myapp/hookhub` | log dir; systemd injects into `HOOKHUB_LOG_DIR` |
| `DEPLOY_SERVICE_USER` | `hookhub` | system user that runs the binary (auto-created) |
| `DEPLOY_SERVICE_NAME` | `hookhub` | unit name → `/etc/systemd/system/hookhub.service` |
| `DEPLOY_GOOS` / `DEPLOY_GOARCH` | `linux` / `amd64` | cross-compile target |
| `DEPLOY_ENV_FILE` | `.env.production` | local file uploaded as `<DEPLOY_REMOTE_DIR>/.env` |

### 2. First-time deploy: `init` + `deploy`

```bash
python scripts/deploy.py init      # create system user → mkdir → install systemd unit → upload .env
python scripts/deploy.py deploy    # test + build + upload + restart
```

> **On host key trust**: every ssh/scp invocation uses `StrictHostKeyChecking=accept-new`, so first-time connections to unknown hosts auto-accept their host key into `~/.ssh/known_hosts`. Known hosts whose fingerprint later changes are strictly refused (MITM-safe).
>
> For "verify fingerprint first" workflows:
>
> ```bash
> python scripts/deploy.py trust-host          # accept and print fingerprint for manual verification
> python scripts/deploy.py trust-host --force  # rotate after server reinstall / key change
> ```

What `deploy` actually does:

1. ssh + sudo preflight
2. **Local `go test ./...` pre-check** — failure aborts the deploy (`--no-tests` to override in a fire drill)
3. Cross-compile via `scripts/build.py`'s `build_one()` — local artifacts and production artifacts share the **exact same** build flags
4. `scp` to `/tmp/hookhub.new`
5. On the remote: snapshot current `bin/hookhub` → `bin/hookhub.prev`, install the new binary, `systemctl restart`, wait 1 s, check `is-active`; on failure echo the last 30 lines of journald and exit non-zero

### 3. systemd hardening notes

`scripts/hookhub.service`:

- runs as a dedicated system user (not root)
- `ProtectSystem=strict` + `ProtectHome=true` + `PrivateTmp=true` — whole filesystem is read-only; only `ReadWritePaths=${DEPLOY_LOG_DIR}` is writable
- `NoNewPrivileges` / `RestrictSUIDSGID` / `ProtectKernel*` / `LockPersonality`
- `KillSignal=SIGTERM` + `TimeoutStopSec=10s` — aligns with `main.go`'s 5 s graceful shutdown
- `Restart=on-failure` + rate cap — 5 failed restarts within 60 s and systemd stops trying (crash-loop guard)
- `Environment=HOOKHUB_LOG_DIR=<remote-log-dir>` — overrides any same-key value from `.env`, keeping the running path aligned with `ReadWritePaths`

### 4. Nginx + HTTPS + rate limit

`scripts/nginx.conf.example` is copy-paste-ready: 80→443 redirect, TLS (Mozilla intermediate), HSTS, rate limit (10 r/s, burst 20), whitelisted routes (everything else 404).

```bash
# 1) Install nginx + certbot
sudo apt update && sudo apt install -y nginx certbot

# 2) DNS: point your domain's A record at the server's public IP

# 3) Firewall
sudo ufw allow 80,443/tcp

# 4) Issue cert
sudo systemctl stop nginx
sudo certbot certonly --standalone -d your.domain.com \
     -m you@example.com --agree-tos --no-eff-email -n

# 5) Install conf
sudo cp scripts/nginx.conf.example /etc/nginx/sites-available/hookhub
sudo sed -i 's/hookhub\.example\.com/your.domain.com/g' /etc/nginx/sites-available/hookhub
sudo ln -sf /etc/nginx/sites-available/hookhub /etc/nginx/sites-enabled/hookhub
sudo rm -f /etc/nginx/sites-enabled/default
sudo mkdir -p /var/www/letsencrypt
sudo nginx -t && sudo systemctl start nginx && sudo systemctl reload nginx

# 6) Verify
curl -i https://your.domain.com/          # 200 + JSON
curl -i https://your.domain.com/ping      # 200 + {"message":"pong"}
curl -i https://your.domain.com/wp-admin  # 404 — the whitelist drops it

# 7) Renewal dry-run
sudo certbot renew --dry-run

# 8) Configure Bugly's backend webhook URL to:
#    https://your.domain.com/webhook/bugly
```

### 5. Day-to-day ops

```bash
python scripts/deploy.py deploy              # test + build + upload + restart
python scripts/deploy.py deploy --no-tests   # skip pre-check (emergency only)
python scripts/deploy.py rollback            # bin/hookhub.prev → bin/hookhub + restart
python scripts/deploy.py config              # changed .env.production only — push .env + restart
python scripts/deploy.py test                # local pre-check (go test ./...)
python scripts/deploy.py build               # cross-compile only (same flags as deploy)
python scripts/deploy.py trust-host          # (optional) pre-accept remote host key
python scripts/deploy.py logs                # journalctl -fu hookhub (Ctrl+C to quit)
python scripts/deploy.py status              # systemctl status
python scripts/deploy.py restart             # / start / stop
python scripts/deploy.py help                # all subcommands + currently-effective config
```

## End-to-end smoke test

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

Expected log lines (each tagged by module):

```
[2026-05-09 16:39:00] [INFO] [bugly]   event=received platformId=1 platform=ANDROID hitCount=1 ...
[2026-05-09 16:39:00] [INFO] [feishu]  event=feishu_send target=ANDROID signed=true status=ok httpStatus=200
[2026-05-09 16:39:00] [INFO] [http]    event=request method=POST path=/webhook/bugly status=200 durationMs=12 clientIp=127.0.0.1
```

Switch `platformId` to `2` to route through the iOS bot instead.
