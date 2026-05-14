// Package feishu posts interactive cards to Feishu custom-bot webhooks.
//
// The package is intentionally source-agnostic: it does not know anything
// about Bugly / GitHub / Sentry payloads. Webhook sources build the card
// (as map[string]any) themselves and pass it to Client.SendCard.
package feishu

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"time"
)

// Client is a concurrency-safe Feishu custom-bot sender.
type Client struct {
	http *http.Client
	log  *slog.Logger
	now  func() time.Time
}

// Target identifies one Feishu custom-bot destination.
//
// Name is a human-readable label used only for logging (e.g. "android-bot");
// it is never sent to Feishu.
type Target struct {
	URL    string
	Secret string // empty = signing disabled
	Name   string
}

// NewClient returns a Client. Pass nil http/logger to use sensible defaults.
func NewClient(client *http.Client, logger *slog.Logger) *Client {
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Client{http: client, log: logger, now: time.Now}
}

// SetClock injects a deterministic time source. Intended for tests.
func (c *Client) SetClock(now func() time.Time) {
	if now != nil {
		c.now = now
	}
}

// SendCard POSTs an interactive-card payload to target.URL. If target.Secret
// is non-empty, a (timestamp, sign) pair is added at the root of the payload
// per Feishu's signed-bot protocol.
//
// Return semantics:
//   - (true,  nil)  on HTTP 2xx
//   - (false, nil)  on non-2xx (logged at WARN, body included)
//   - (false, err)  on transport-level failure
func (c *Client) SendCard(ctx context.Context, target Target, card map[string]any) (bool, error) {
	started := time.Now()

	root := map[string]any{
		"msg_type": "interactive",
		"card":     card,
	}
	if target.Secret != "" {
		ts := c.now().Unix()
		root["timestamp"] = strconv.FormatInt(ts, 10)
		root["sign"] = Sign(ts, target.Secret)
	}

	body, err := json.Marshal(root)
	if err != nil {
		return false, fmt.Errorf("marshal payload: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target.URL, bytes.NewReader(body))
	if err != nil {
		return false, err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		c.log.Error("event=feishu_send",
			"target", target.Name,
			"signed", target.Secret != "",
			"status", "fail",
			"durationMs", time.Since(started).Milliseconds(),
			"reason", err.Error())
		return false, err
	}
	defer resp.Body.Close()

	ok := resp.StatusCode >= 200 && resp.StatusCode < 300
	if !ok {
		b, _ := io.ReadAll(resp.Body)
		c.log.Warn("event=feishu_send_fail",
			"target", target.Name,
			"httpStatus", resp.StatusCode,
			"body", string(b))
	}
	statusLabel := "fail"
	if ok {
		statusLabel = "ok"
	}
	c.log.Info("event=feishu_send",
		"target", target.Name,
		"signed", target.Secret != "",
		"status", statusLabel,
		"httpStatus", resp.StatusCode,
		"durationMs", time.Since(started).Milliseconds())
	return ok, nil
}
