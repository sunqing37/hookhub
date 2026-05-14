package bugly

import "fmt"

// buildCard renders the Bugly alert as a Feishu interactive card.
// Returned as map[string]any so the Feishu client can marshal it directly.
func buildCard(p Platform, content EventContent, hits []CrashData) map[string]any {
	elements := []any{
		textElement(fmt.Sprintf("**本次推送命中阈值数据 %d 条**(共 %d 条)", len(hits), len(content.Datas))),
	}
	for _, d := range hits {
		elements = append(elements, crashElement(d, content.AppURL))
	}
	elements = append(elements, textElement(fmt.Sprintf("appId: `%s` · 数据日期: %s", content.AppID, content.Date)))

	return map[string]any{
		"config": map[string]any{"wide_screen_mode": true},
		"header": map[string]any{
			"template": "red",
			"title": map[string]any{
				"tag":     "plain_text",
				"content": fmt.Sprintf("【Bugly 崩溃告警·%s】%s · %s", p.String(), content.AppName, content.Date),
			},
		},
		"elements": elements,
	}
}

func textElement(md string) map[string]any {
	return map[string]any{
		"tag": "div",
		"text": map[string]any{
			"tag":     "lark_md",
			"content": md,
		},
	}
}

func crashElement(d CrashData, fallbackURL string) map[string]any {
	fields := []any{
		fieldElement(fmt.Sprintf("**版本**\n%s", d.Version)),
		fieldElement(fmt.Sprintf("**崩溃用户**\n%d", d.CrashUser)),
		fieldElement(fmt.Sprintf("**崩溃次数**\n%d", d.CrashCount)),
	}
	if d.AccessUser > 0 {
		fields = append(fields, fieldElement(fmt.Sprintf("**联网用户**\n%d", d.AccessUser)))
	}
	obj := map[string]any{
		"tag":    "div",
		"fields": fields,
	}
	target := d.URL
	if target == "" {
		target = fallbackURL
	}
	if target != "" {
		obj["extra"] = map[string]any{
			"tag":  "button",
			"type": "primary",
			"text": map[string]any{
				"tag":     "plain_text",
				"content": "查看详情",
			},
			"url": target,
		}
	}
	return obj
}

func fieldElement(md string) map[string]any {
	return map[string]any{
		"is_short": true,
		"text": map[string]any{
			"tag":     "lark_md",
			"content": md,
		},
	}
}
