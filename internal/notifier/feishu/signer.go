package feishu

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"strconv"
)

// Sign computes the Feishu custom-bot signature.
//
// Algorithm: HmacSHA256 keyed by the UTF-8 bytes of "${timestamp}\n${secret}",
// applied to an empty payload, then Base64 encoded.
//
// Reference: https://open.feishu.cn/document/client-docs/bot-v3/add-custom-bot
func Sign(timestamp int64, secret string) string {
	stringToSign := strconv.FormatInt(timestamp, 10) + "\n" + secret
	mac := hmac.New(sha256.New, []byte(stringToSign))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}
