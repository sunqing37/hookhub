package feishu_test

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"strconv"
	"testing"

	"hookhub/internal/notifier/feishu"
)

func TestSign_Deterministic(t *testing.T) {
	a := feishu.Sign(1700000000, "secret-x")
	b := feishu.Sign(1700000000, "secret-x")
	if a != b {
		t.Fatalf("expected deterministic signature, got %s vs %s", a, b)
	}
}

func TestSign_DifferentSecret(t *testing.T) {
	if feishu.Sign(1700000000, "a") == feishu.Sign(1700000000, "b") {
		t.Fatal("different secrets must produce different signatures")
	}
}

func TestSign_DifferentTimestamp(t *testing.T) {
	if feishu.Sign(1700000000, "secret") == feishu.Sign(1700000001, "secret") {
		t.Fatal("different timestamps must produce different signatures")
	}
}

func TestSign_LengthIs32Bytes(t *testing.T) {
	sig := feishu.Sign(1700000000, "x")
	raw, err := base64.StdEncoding.DecodeString(sig)
	if err != nil {
		t.Fatalf("invalid base64: %v", err)
	}
	if len(raw) != 32 {
		t.Fatalf("expected 32-byte SHA-256 digest, got %d", len(raw))
	}
}

func TestSign_MatchesFeishuSpec(t *testing.T) {
	const (
		ts     int64 = 1671004800
		secret       = "U1SG6kCavKcpQsGYdnS6Dg"
	)
	stringToSign := strconv.FormatInt(ts, 10) + "\n" + secret
	mac := hmac.New(sha256.New, []byte(stringToSign))
	want := base64.StdEncoding.EncodeToString(mac.Sum(nil))

	if got := feishu.Sign(ts, secret); got != want {
		t.Fatalf("Sign mismatch:\nwant %s\ngot  %s", want, got)
	}
}
