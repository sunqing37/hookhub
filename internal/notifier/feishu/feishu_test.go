package feishu_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"hookhub/internal/notifier/feishu"
)

type capturingServer struct {
	*httptest.Server
	method      string
	contentType string
	body        []byte
}

func newCapturingServer(t *testing.T, status int) *capturingServer {
	t.Helper()
	cs := &capturingServer{}
	cs.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cs.method = r.Method
		cs.contentType = r.Header.Get("Content-Type")
		cs.body, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"code":0,"msg":"ok"}`))
	}))
	t.Cleanup(cs.Server.Close)
	return cs
}

func sampleCard() map[string]any {
	return map[string]any{
		"config": map[string]any{"wide_screen_mode": true},
		"header": map[string]any{
			"template": "red",
			"title":    map[string]any{"tag": "plain_text", "content": "test"},
		},
		"elements": []any{},
	}
}

func TestClient_SendCard_NoSecret(t *testing.T) {
	srv := newCapturingServer(t, http.StatusOK)
	c := feishu.NewClient(srv.Client(), nil)

	ok, err := c.SendCard(context.Background(),
		feishu.Target{URL: srv.URL, Name: "x"},
		sampleCard(),
	)
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		t.Fatal("expected ok=true")
	}
	if srv.method != http.MethodPost {
		t.Errorf("method = %s", srv.method)
	}
	if srv.contentType != "application/json" {
		t.Errorf("content-type = %s", srv.contentType)
	}

	var root map[string]any
	if err := json.Unmarshal(srv.body, &root); err != nil {
		t.Fatal(err)
	}
	if _, has := root["sign"]; has {
		t.Error("must not include sign without secret")
	}
	if _, has := root["timestamp"]; has {
		t.Error("must not include timestamp without secret")
	}
	if root["msg_type"] != "interactive" {
		t.Errorf("msg_type = %v", root["msg_type"])
	}
}

func TestClient_SendCard_WithSecret_IncludesSign(t *testing.T) {
	srv := newCapturingServer(t, http.StatusOK)
	c := feishu.NewClient(srv.Client(), nil)
	const ts int64 = 1700000000
	c.SetClock(func() time.Time { return time.Unix(ts, 0) })

	if _, err := c.SendCard(context.Background(),
		feishu.Target{URL: srv.URL, Secret: "android-secret", Name: "x"},
		sampleCard(),
	); err != nil {
		t.Fatal(err)
	}

	var root map[string]any
	if err := json.Unmarshal(srv.body, &root); err != nil {
		t.Fatal(err)
	}
	if root["timestamp"] != "1700000000" {
		t.Errorf("timestamp = %v", root["timestamp"])
	}
	want := feishu.Sign(ts, "android-secret")
	if root["sign"] != want {
		t.Errorf("sign mismatch: got %v want %s", root["sign"], want)
	}
}

func TestClient_Non2xxReturnsFalse(t *testing.T) {
	srv := newCapturingServer(t, http.StatusInternalServerError)
	c := feishu.NewClient(srv.Client(), nil)

	ok, err := c.SendCard(context.Background(),
		feishu.Target{URL: srv.URL, Name: "x"},
		sampleCard(),
	)
	if err != nil {
		t.Fatal(err)
	}
	if ok {
		t.Fatal("expected ok=false on 5xx")
	}
}
