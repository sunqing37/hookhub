// Package bugly implements the Bugly crash-webhook source.
//
// It parses Bugly's payload, applies threshold rules and forwards platform-
// matched alerts to per-platform Feishu custom bots. Source is wired into the
// HTTP router via webhook.Source.
package bugly

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"

	"github.com/gin-gonic/gin"

	"hookhub/internal/notifier/feishu"
)

// maxBodyBytes caps the webhook payload size we are willing to parse. Bugly
// payloads are small JSON documents; anything larger is almost certainly a
// misconfiguration or abuse.
const maxBodyBytes = 1 << 20 // 1 MiB

// Sender is the minimum interface Source needs from a Feishu client.
// Production wires *feishu.Client; tests substitute a recording stub.
type Sender interface {
	SendCard(ctx context.Context, target feishu.Target, card map[string]any) (bool, error)
}

// Source consumes Bugly webhook POSTs and routes alerts to platform-specific
// Feishu bots when thresholds are crossed. It implements webhook.Source.
type Source struct {
	cfg    *Config
	eval   *Evaluator
	sender Sender
	log    *slog.Logger
}

// NewSource wires a Bugly source. Pass nil logger for slog.Default.
func NewSource(cfg *Config, sender Sender, logger *slog.Logger) *Source {
	if logger == nil {
		logger = slog.Default()
	}
	return &Source{
		cfg:    cfg,
		eval:   NewEvaluator(cfg),
		sender: sender,
		log:    logger,
	}
}

// Name implements webhook.Source.
func (s *Source) Name() string { return "bugly" }

// Method implements webhook.Source.
func (s *Source) Method() string { return http.MethodPost }

// Handle implements webhook.Source.
func (s *Source) Handle(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxBodyBytes)

	raw, err := io.ReadAll(c.Request.Body)
	if err != nil {
		s.log.Warn("event=read_error", "reason", err.Error())
		c.String(http.StatusBadRequest, "invalid payload")
		return
	}

	var payload WebhookPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		head := raw
		if len(head) > 500 {
			head = head[:500]
		}
		s.log.Warn("event=parse_error", "reason", err.Error(), "bodyHead", string(head))
		c.String(http.StatusBadRequest, "invalid payload")
		return
	}

	content := payload.EventContent

	var hits []CrashData
	for _, d := range content.Datas {
		if s.eval.ShouldAlert(d) {
			hits = append(hits, d)
		}
	}

	platform, ok := PlatformFromID(content.PlatformID)
	platformLabel := "unknown"
	if ok {
		platformLabel = platform.String()
	}

	s.log.Info("event=received",
		"eventType", payload.EventType,
		"appId", content.AppID,
		"appName", content.AppName,
		"platformId", content.PlatformID,
		"platform", platformLabel,
		"totalDatas", len(content.Datas),
		"hitCount", len(hits))

	switch {
	case len(hits) == 0:
		// Nothing crossed the threshold; ack 200.
	case !ok:
		s.log.Warn("event=platform_unresolved",
			"platformId", content.PlatformID,
			"hitCount", len(hits))
	default:
		target := feishu.Target{
			URL:    s.cfg.WebhookFor(platform),
			Secret: s.cfg.SecretFor(platform),
			Name:   platform.String(),
		}
		card := buildCard(platform, content, hits)
		if _, err := s.sender.SendCard(c.Request.Context(), target, card); err != nil {
			s.log.Error("event=notifier_unexpected", "reason", err.Error())
		}
	}

	c.String(http.StatusOK, "ok")
}
