package bugly

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

// Config is the Bugly source's runtime configuration: per-platform Feishu
// destinations + signing secrets + alert thresholds.
type Config struct {
	AndroidWebhook string
	IOSWebhook     string
	AndroidSecret  string // empty = signing disabled
	IOSSecret      string // empty = signing disabled
	UserThreshold  int    // crashUser >= UserThreshold triggers an alert
	CountThreshold int    // crashCount >= CountThreshold triggers an alert
}

const (
	envAndroidWebhook = "BUGLY_FEISHU_ANDROID_WEBHOOK"
	envIOSWebhook     = "BUGLY_FEISHU_IOS_WEBHOOK"
	envAndroidSecret  = "BUGLY_FEISHU_ANDROID_SECRET"
	envIOSSecret      = "BUGLY_FEISHU_IOS_SECRET"
	envCrashUser      = "BUGLY_THRESHOLD_CRASH_USER"
	envCrashCount     = "BUGLY_THRESHOLD_CRASH_COUNT"

	defaultUserThreshold  = 10
	defaultCountThreshold = 50
)

// LoadConfig builds a Config from env. Pass nil for os.Getenv.
//
// AndroidWebhook and IOSWebhook are required; everything else has defaults.
func LoadConfig(getEnv func(string) string) (*Config, error) {
	if getEnv == nil {
		getEnv = os.Getenv
	}
	required := func(name string) (string, error) {
		v := strings.TrimSpace(getEnv(name))
		if v == "" {
			return "", fmt.Errorf("environment variable %s is required", name)
		}
		return v, nil
	}
	optInt := func(name string, def int) int {
		if v, err := strconv.Atoi(strings.TrimSpace(getEnv(name))); err == nil {
			return v
		}
		return def
	}

	androidHook, err := required(envAndroidWebhook)
	if err != nil {
		return nil, err
	}
	iosHook, err := required(envIOSWebhook)
	if err != nil {
		return nil, err
	}

	return &Config{
		AndroidWebhook: androidHook,
		IOSWebhook:     iosHook,
		AndroidSecret:  strings.TrimSpace(getEnv(envAndroidSecret)),
		IOSSecret:      strings.TrimSpace(getEnv(envIOSSecret)),
		UserThreshold:  optInt(envCrashUser, defaultUserThreshold),
		CountThreshold: optInt(envCrashCount, defaultCountThreshold),
	}, nil
}

// WebhookFor returns the Feishu webhook URL configured for the given platform.
func (c *Config) WebhookFor(p Platform) string {
	switch p {
	case PlatformAndroid:
		return c.AndroidWebhook
	case PlatformIOS:
		return c.IOSWebhook
	}
	return ""
}

// SecretFor returns the (trimmed) signing secret for the given platform; empty
// string means signing is disabled for that platform.
func (c *Config) SecretFor(p Platform) string {
	switch p {
	case PlatformAndroid:
		return strings.TrimSpace(c.AndroidSecret)
	case PlatformIOS:
		return strings.TrimSpace(c.IOSSecret)
	}
	return ""
}
