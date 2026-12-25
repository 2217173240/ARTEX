package notify

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"
)

// feishuChannel 实现飞书（含 Lark）自定义机器人，走交互式卡片。
//
// 平台特性：
//   - 加签算法与钉钉**不同**，且极易写错，见 feishuSign 注释。
//   - 与钉钉一样把业务错误塞在 HTTP 200 的 body 里（code != 0）。
//   - 卡片 header 支持颜色模板，用级别映射配色，让人在消息列表里一眼看出严重程度。
type feishuChannel struct{}

func (feishuChannel) Kind() string { return KindFeishu }

// 飞书自定义机器人约 5 次/秒，折合 100 次/分钟。
func (feishuChannel) DefaultRatePerMin() int { return 100 }

// Webhook 地址末段即机器人唯一标识，属凭据。
func (feishuChannel) SecretKeys() []string { return []string{"webhook", "secret"} }

// 同理：改 Webhook 地址必须对新地址重新表态签名密钥。
func (feishuChannel) DestinationKeys() []string { return []string{"webhook"} }

func (feishuChannel) Validate(cfg map[string]any) error {
	hook := cfgString(cfg, "webhook")
	if hook == "" {
		return errors.New("缺少 Webhook 地址")
	}
	if err := validateHTTPURL(hook); err != nil {
		return fmt.Errorf("Webhook 地址无效: %w", err)
	}
	return nil
}

func (c feishuChannel) Send(ctx context.Context, cfg map[string]any, m Message) (int, error) {
	if err := c.Validate(cfg); err != nil {
		return 0, Permanent(err)
	}
	ts, sign := "", ""
	// 加签参数与消息同层，且只在配置了 secret 时出现。
	if secret := cfgString(cfg, "secret"); secret != "" {
		ts = strconv.FormatInt(time.Now().Unix(), 10)
		sign = feishuSign(ts, secret)
	}
	payload, kept, err := feishuPayload(m, ts, sign)
	if err != nil {
		return 0, Permanent(err)
	}
	raw, err := doJSON(ctx, "POST", cfgString(cfg, "webhook"), nil, payload)
	if err != nil {
		return 0, err
	}
	var res struct {
		Code int `json:"code"`
		// 部分版本的飞书 hook 用这套字段名，一并兼容。
		StatusCode int `json:"StatusCode"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return 0, errors.New("无法解析飞书响应")
	}
	if res.Code != 0 {
		// 11232 是限流：同一条消息稍后可成功，保持可重试。
		if res.Code == 11232 {
			return 0, fmt.Errorf("飞书限流 %d", res.Code)
		}
		return 0, Permanent(fmt.Errorf("飞书返回错误 %d", res.Code))
	}
	if res.StatusCode != 0 {
		if res.StatusCode == 11232 {
			return 0, fmt.Errorf("飞书限流 %d", res.StatusCode)
		}
		return 0, Permanent(fmt.Errorf("飞书返回错误 %d", res.StatusCode))
	}
	return kept, nil
}

// feishuSign 按飞书官方规则计算签名。
//
// 这里特别容易踩坑：官方样例是
//
//	hmac.new(string_to_sign.encode(), digestmod=sha256)
//
// 也就是 **key = timestamp + "\n" + secret，message 为空**，而不是直觉上的
// 「key=secret, message=stringToSign」——那正是钉钉的算法。两边算法刚好反过来，
// 照着另一家的实现写必然签名校验失败（报 19021）。
func feishuSign(timestamp, secret string) string {
	stringToSign := timestamp + "\n" + secret
	mac := hmac.New(sha256.New, []byte(stringToSign))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

// feishuSeverityTemplate 把漏洞级别映射到卡片 header 配色模板。
// 未知级别用 grey——不用 blue，免得和 low 混淆。
func feishuSeverityTemplate(severity string) string {
	switch severity {
	case "critical":
		return "red"
	case "high":
		return "orange"
	case "medium":
		return "yellow"
	case "low":
		return "blue"
	default:
		return "grey"
	}
}

// 飞书自定义机器人限制整个请求体为 20 KB；采用十进制字节数。
const feishuMaxRequestBytes = 20000

// feishuPayload 使用与 doJSON 相同的序列化方式计量完整请求，保留可发送的条目前缀。
func feishuPayload(m Message, timestamp, sign string) (map[string]any, int, error) {
	if len(m.Items) == 0 {
		return nil, 0, errors.New("飞书消息没有条目")
	}
	limit := len(m.Items)
	if !m.Batch {
		limit = 1
	}
	build := func(n int) (map[string]any, int, error) {
		payload := map[string]any{"msg_type": "interactive", "card": feishuCard(m, n)}
		if timestamp != "" {
			payload["timestamp"] = timestamp
			payload["sign"] = sign
		}
		raw, err := json.Marshal(payload)
		if err != nil {
			return nil, 0, fmt.Errorf("构造飞书请求体失败: %w", err)
		}
		return payload, len(raw), nil
	}
	// 完整批次省略续发说明，可能比最后一个部分前缀更小，必须先单独判断。
	full, size, err := build(limit)
	if err != nil {
		return nil, 0, err
	}
	if size <= feishuMaxRequestBytes {
		return full, limit, nil
	}
	var best map[string]any
	kept := 0
	for n := 1; n < limit; n++ {
		payload, size, err := build(n)
		if err != nil {
			return nil, 0, err
		}
		if size > feishuMaxRequestBytes {
			break
		}
		best, kept = payload, n
	}
	if kept == 0 {
		return nil, 0, errors.New("飞书首条消息及必要元数据超过请求体大小限制")
	}
	return best, kept, nil
}

// feishuCard 按指定条目前缀构造卡片，汇总说明保留原始总数及剩余条数。
func feishuCard(m Message, kept int) map[string]any {
	elements := []any{}
	if m.Batch {
		// 先按整条打包再拼头部：头部要写「其余 N 条将在下一条消息继续」，
		// N 必须来自实际装下的条数。
		items := m.Items[:kept]
		elements = append(elements, feishuMarkdownDiv(markdownBatchIntro(m, items, len(m.Items))))
		for i, it := range items {
			elements = append(elements, feishuMarkdownDiv(feishuBatchLine(it, i+1)))
		}
		if m.HomeURL != "" {
			elements = append(elements, feishuButton("在平台中查看全部", m.HomeURL))
		}
	} else if len(m.Items) > 0 {
		it := m.Items[0]
		elements = append(elements, feishuMarkdownDiv(feishuItemLines(it)))
		if it.DetailURL != "" {
			elements = append(elements, feishuButton("查看详情", it.DetailURL))
		}
	}

	card := map[string]any{
		"config":   map[string]any{"wide_screen_mode": true},
		"header":   map[string]any{"title": map[string]any{"tag": "plain_text", "content": markdownTitle(m)}},
		"elements": elements,
	}
	if len(m.Items) > 0 {
		card["header"].(map[string]any)["template"] = feishuSeverityTemplate(m.Items[0].Severity)
	}
	return card
}

func feishuMarkdownDiv(content string) map[string]any {
	return map[string]any{"tag": "div", "text": map[string]any{"tag": "lark_md", "content": content}}
}

func feishuButton(label, url string) map[string]any {
	return map[string]any{
		"tag": "action",
		"actions": []any{map[string]any{
			"tag":  "button",
			"text": map[string]any{"tag": "lark_md", "content": label},
			"url":  url,
			"type": "primary",
		}},
	}
}

// feishuItemLines 渲染单个漏洞的 lark_md 正文。
//
// lark_md 与 markdown 是同族的文本格式，同样会解析链接与强调，所以来自外部
// 的字段一律过 markdownText（单行化 + 转义）——否则一条漏洞标题就能在
// 飞书里变成可点击的外链。
func feishuItemLines(it Item) string {
	out := fmt.Sprintf("**%s**", withSeverityEscaped("%s · %s", it.Severity, markdownText(it.Title(), 0), markdownLabel))
	if it.IsStatusChange() {
		out += fmt.Sprintf("\n**状态变更**：%s → %s",
			markdownText(StatusLabel(it.FromStatus), 0), markdownText(StatusLabel(it.ToStatus), 0))
	}
	if it.VulnClass != "" && it.VulnClass != it.Title() {
		out += fmt.Sprintf("\n**类型**：%s", markdownText(it.VulnClass, 0))
	}
	if a := assetLine(it.Assets, maxAssetsShown); a != "" {
		out += fmt.Sprintf("\n**资产**：%s", markdownText(a, 0))
	}
	if it.Summary != "" {
		if s := markdownText(it.Summary, maxSummaryRunes); s != "" {
			out += fmt.Sprintf("\n**摘要**：%s", s)
		}
	}
	return out
}

// feishuBatchLine 渲染汇总卡片里的一条。
func feishuBatchLine(it Item, index int) string {
	line := fmt.Sprintf("**%d. %s**", index, withSeverityEscaped("%s · %s", it.Severity, markdownText(it.Title(), 0), markdownLabel))
	if a := assetLine(it.Assets, maxAssetsShown); a != "" {
		line += " — " + markdownText(a, 0)
	}
	return line
}
