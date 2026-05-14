package bugly_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/gin-gonic/gin"

	"hookhub/internal/notifier/feishu"
	"hookhub/internal/webhook/bugly"
)

func init() {
	gin.SetMode(gin.TestMode)
	gin.DefaultWriter = io.Discard
	gin.DefaultErrorWriter = io.Discard
}

type recordingSender struct {
	calls      atomic.Int64
	lastTarget atomic.Pointer[feishu.Target]
	failOnSend bool
}

func (r *recordingSender) SendCard(_ context.Context, t feishu.Target, _ map[string]any) (bool, error) {
	r.calls.Add(1)
	tt := t
	r.lastTarget.Store(&tt)
	if r.failOnSend {
		return false, errors.New("boom")
	}
	return true, nil
}

func payload(crashUser, crashCount, platformID int) string {
	return fmt.Sprintf(`{
      "eventType":"newCrash","timestamp":1700000000,"isEncrypt":0,"signature":"",
      "eventContent":{
        "appId":"app1","platformId":%d,"appName":"Demo","date":"2026-05-06","appUrl":"https://bugly.example",
        "datas":[{"accessUser":100,"crashCount":%d,"crashUser":%d,"version":"1.0","url":""}]
      }
    }`, platformID, crashCount, crashUser)
}

func newEngine(s *recordingSender) *gin.Engine {
	cfg := &bugly.Config{
		AndroidWebhook: "http://android.example",
		IOSWebhook:     "http://ios.example",
		UserThreshold:  10,
		CountThreshold: 50,
	}
	src := bugly.NewSource(cfg, s, nil)

	r := gin.New()
	r.Handle(src.Method(), "/webhook/"+src.Name(), src.Handle)
	return r
}

func do(t *testing.T, r *gin.Engine, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/webhook/bugly", bytes.NewReader([]byte(body)))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func TestSource_NameMethod(t *testing.T) {
	src := bugly.NewSource(&bugly.Config{}, &recordingSender{}, nil)
	if src.Name() != "bugly" {
		t.Errorf("Name = %q", src.Name())
	}
	if src.Method() != http.MethodPost {
		t.Errorf("Method = %q", src.Method())
	}
}

func TestSource_HitsAndroid_RoutesToAndroidBot(t *testing.T) {
	s := &recordingSender{}
	rec := do(t, newEngine(s), payload(50, 100, 1))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if got := s.calls.Load(); got != 1 {
		t.Errorf("calls = %d, want 1", got)
	}
	if tt := s.lastTarget.Load(); tt == nil || tt.URL != "http://android.example" {
		t.Errorf("target = %+v, want android.example", tt)
	}
}

func TestSource_HitsIOS_RoutesToIOSBot(t *testing.T) {
	s := &recordingSender{}
	rec := do(t, newEngine(s), payload(50, 100, 2))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if tt := s.lastTarget.Load(); tt == nil || tt.URL != "http://ios.example" {
		t.Errorf("target = %+v, want ios.example", tt)
	}
}

func TestSource_UnknownPlatform_HitButSkipped(t *testing.T) {
	s := &recordingSender{}
	rec := do(t, newEngine(s), payload(50, 100, 9))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if got := s.calls.Load(); got != 0 {
		t.Errorf("calls = %d, want 0 (unknown platformId must skip)", got)
	}
}

func TestSource_MissThreshold_NoSend(t *testing.T) {
	s := &recordingSender{}
	rec := do(t, newEngine(s), payload(1, 1, 1))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if got := s.calls.Load(); got != 0 {
		t.Errorf("calls = %d, want 0", got)
	}
}

func TestSource_InvalidJSON_400(t *testing.T) {
	s := &recordingSender{}
	rec := do(t, newEngine(s), "not-json")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	if got := s.calls.Load(); got != 0 {
		t.Errorf("calls = %d, want 0", got)
	}
}

func TestSource_SenderError_Still200(t *testing.T) {
	s := &recordingSender{failOnSend: true}
	rec := do(t, newEngine(s), payload(50, 100, 1))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if got := s.calls.Load(); got != 1 {
		t.Errorf("calls = %d, want 1", got)
	}
}
