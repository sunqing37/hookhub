package bugly

// WebhookPayload mirrors the JSON shape that Bugly POSTs to /webhook/bugly.
type WebhookPayload struct {
	EventType    string       `json:"eventType"`
	Timestamp    int64        `json:"timestamp"`
	IsEncrypt    int          `json:"isEncrypt"`
	EventContent EventContent `json:"eventContent"`
	Signature    string       `json:"signature"`
}

// EventContent is the inner envelope describing one batch of crash data for
// one app on one platform.
type EventContent struct {
	AppID      string      `json:"appId"`
	PlatformID int         `json:"platformId"`
	AppName    string      `json:"appName"`
	Date       string      `json:"date"`
	AppURL     string      `json:"appUrl"`
	Datas      []CrashData `json:"datas"`
}

// CrashData is one row in a Bugly batch.
type CrashData struct {
	AccessUser int     `json:"accessUser"`
	CrashCount int     `json:"crashCount"`
	CrashUser  int     `json:"crashUser"`
	Version    string  `json:"version"`
	URL        string  `json:"url"`
	TagID      *string `json:"tagId,omitempty"`
	TagName    *string `json:"tagName,omitempty"`
	Type       *int    `json:"type,omitempty"`
}
