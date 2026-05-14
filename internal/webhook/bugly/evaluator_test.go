package bugly_test

import (
	"testing"

	"hookhub/internal/webhook/bugly"
)

func newEvaluator() *bugly.Evaluator {
	return bugly.NewEvaluator(&bugly.Config{
		UserThreshold:  10,
		CountThreshold: 50,
	})
}

func TestEvaluator(t *testing.T) {
	eval := newEvaluator()
	cases := []struct {
		name string
		data bugly.CrashData
		want bool
	}{
		{"below both", bugly.CrashData{CrashUser: 1, CrashCount: 1}, false},
		{"equal user", bugly.CrashData{CrashUser: 10, CrashCount: 0}, true},
		{"equal count", bugly.CrashData{CrashUser: 0, CrashCount: 50}, true},
		{"over both", bugly.CrashData{CrashUser: 99, CrashCount: 99}, true},
	}
	for _, c := range cases {
		c := c
		t.Run(c.name, func(t *testing.T) {
			if got := eval.ShouldAlert(c.data); got != c.want {
				t.Errorf("ShouldAlert(%+v) = %v, want %v", c.data, got, c.want)
			}
		})
	}
}

func TestPlatformFromID(t *testing.T) {
	cases := []struct {
		id     int
		want   bugly.Platform
		wantOk bool
	}{
		{1, bugly.PlatformAndroid, true},
		{2, bugly.PlatformIOS, true},
		{0, 0, false},
		{9, 0, false},
	}
	for _, c := range cases {
		got, ok := bugly.PlatformFromID(c.id)
		if got != c.want || ok != c.wantOk {
			t.Errorf("PlatformFromID(%d) = (%v, %v), want (%v, %v)", c.id, got, ok, c.want, c.wantOk)
		}
	}
}

func TestPlatformString(t *testing.T) {
	if got := bugly.PlatformAndroid.String(); got != "ANDROID" {
		t.Errorf("ANDROID label = %q", got)
	}
	if got := bugly.PlatformIOS.String(); got != "IOS" {
		t.Errorf("IOS label = %q", got)
	}
}

func TestConfig_WebhookAndSecretRouting(t *testing.T) {
	cfg := &bugly.Config{
		AndroidWebhook: "https://hook/android",
		IOSWebhook:     "https://hook/ios",
		AndroidSecret:  "android-sec",
		IOSSecret:      " ", // blank should come back as ""
	}
	if got := cfg.WebhookFor(bugly.PlatformAndroid); got != "https://hook/android" {
		t.Errorf("android webhook = %q", got)
	}
	if got := cfg.WebhookFor(bugly.PlatformIOS); got != "https://hook/ios" {
		t.Errorf("ios webhook = %q", got)
	}
	if got := cfg.SecretFor(bugly.PlatformAndroid); got != "android-sec" {
		t.Errorf("android secret = %q", got)
	}
	if got := cfg.SecretFor(bugly.PlatformIOS); got != "" {
		t.Errorf("ios secret should be empty after trim, got %q", got)
	}
}

func TestLoadConfig_Defaults(t *testing.T) {
	stub := map[string]string{
		"BUGLY_FEISHU_ANDROID_WEBHOOK": "https://x/android",
		"BUGLY_FEISHU_IOS_WEBHOOK":     "https://x/ios",
	}
	cfg, err := bugly.LoadConfig(func(k string) string { return stub[k] })
	if err != nil {
		t.Fatal(err)
	}
	if cfg.UserThreshold != 10 || cfg.CountThreshold != 50 {
		t.Errorf("defaults wrong: user=%d count=%d", cfg.UserThreshold, cfg.CountThreshold)
	}
}

func TestLoadConfig_RequiresWebhooks(t *testing.T) {
	cases := []map[string]string{
		{},
		{"BUGLY_FEISHU_ANDROID_WEBHOOK": "https://x"},
	}
	for i, stub := range cases {
		_, err := bugly.LoadConfig(func(k string) string { return stub[k] })
		if err == nil {
			t.Errorf("case %d: expected error", i)
		}
	}
}
