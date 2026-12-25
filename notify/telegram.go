package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// telegramTextLimit 是 Telegram sendMessage 的 text 字段上限（按 UTF-16 代码单元计，
// 超出 BMP 的字符如 emoji 占 2 个单元）。
const telegramTextLimit = 4096

// telegramChannel 实现 Telegram Bot API。
//
// 平台特性：
//   - 鉴权全部在 URL path 里（/bot<token>/sendMessage），无需加签。
//   - 用 HTML 解析模式而不是 MarkdownV2：MarkdownV2 要求转义 `_*[]()~`>#+-=|{}.!`
//     共 18 个字符，漏一个就整条消息被拒；HTML 只需转义 & < > 三个。
//   - 业务错误同样藏在 HTTP 200 里，靠 ok 字段判断。
type telegramChannel struct{}

func (telegramChannel) Kind() string { return KindTelegram }

// Telegram 单聊约 1 条/秒、群组 20 条/分钟。取保守值。
func (telegramChannel) DefaultRatePerMin() int { return 20 }

// Bot Token 是完整凭据；chat_id 只是收件人，不算秘密（拿到它没有 Token 也发不了消息）。
func (telegramChannel) SecretKeys() []string { return []string{"bot_token"} }

// base_url 决定 Token 被发往哪个 API 端点（如自建反代），改它必须重新表态 Token。
func (telegramChannel) DestinationKeys() []string { return []string{"base_url"} }

func (telegramChannel) Validate(cfg map[string]any) error {
	if _, err := telegramPrivacyBrief(cfg); err != nil {
		return err
	}
	if cfgString(cfg, "bot_token") == "" {
		return errors.New("缺少 Bot Token")
	}
	if cfgString(cfg, "chat_id") == "" {
		return errors.New("缺少 Chat ID")
	}
	if base := cfgString(cfg, "base_url"); base != "" {
		if err := validateHTTPURL(base); err != nil {
			return fmt.Errorf("API 地址无效: %w", err)
		}
	}
	return nil
}

func (c telegramChannel) Send(ctx context.Context, cfg map[string]any, m Message) (int, error) {
	if err := c.Validate(cfg); err != nil {
		return 0, Permanent(err)
	}
	endpoint, err := telegramEndpoint(cfg)
	if err != nil {
		return 0, Permanent(err)
	}
	text, kept, err := telegramConfiguredHTML(cfg, m)
	if err != nil {
		return 0, Permanent(err)
	}
	payload := map[string]any{
		"chat_id":                  cfgString(cfg, "chat_id"),
		"text":                     text,
		"parse_mode":               "HTML",
		"disable_web_page_preview": false,
	}
	raw, err := doJSON(ctx, "POST", endpoint, nil, payload)
	if err != nil {
		return 0, err
	}
	var res struct {
		OK        bool `json:"ok"`
		ErrorCode int  `json:"error_code"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return 0, errors.New("无法解析 Telegram 响应")
	}
	if res.OK {
		return kept, nil
	}
	// 429 是限流，退避后重试有效；其余（400 参数错、401 token 错、403 被拉黑、
	// 404 chat 不存在）都是配置问题，重试不会自愈。
	if res.ErrorCode == 429 {
		return 0, fmt.Errorf("Telegram 限流 %d", res.ErrorCode)
	}
	return 0, Permanent(fmt.Errorf("Telegram 返回错误 %d", res.ErrorCode))
}

// 配置必须为 JSON 布尔值；错误配置阻止发送，避免降级为完整正文。
func telegramPrivacyBrief(cfg map[string]any) (bool, error) {
	v, present := cfg["privacy_brief"]
	if !present {
		return false, nil
	}
	enabled, ok := v.(bool)
	if !ok {
		return false, errors.New("隐私简报必须为布尔值")
	}
	return enabled, nil
}

func telegramConfiguredHTML(cfg map[string]any, m Message) (string, int, error) {
	brief, err := telegramPrivacyBrief(cfg)
	if err != nil {
		return "", 0, err
	}
	if brief {
		text, kept := telegramBriefHTML(m)
		return text, kept, nil
	}
	text, kept := telegramHTML(m)
	return text, kept, nil
}

// 简报只从数值编号与白名单严重性构造正文，不读取任何自由文本或链接。
func telegramBriefLine(it Item) string {
	severity := "unknown"
	switch strings.ToLower(strings.TrimSpace(it.Severity)) {
	case "critical":
		severity = "critical"
	case "high":
		severity = "high"
	case "medium":
		severity = "medium"
	case "low":
		severity = "low"
	case "info":
		severity = "info"
	}
	if it.FindingID > 0 {
		return fmt.Sprintf("FindingID %d · %s", it.FindingID, severity)
	}
	return severity
}

func telegramBriefHTML(m Message) (string, int) {
	items := m.Items
	if !m.Batch && len(items) > 1 {
		items = items[:1]
	}
	kept := packItemCount(items, telegramTextLimit, telegramReservedUnits, "", utf16Size, func(it Item, _ int) string {
		return "\n" + telegramBriefLine(it)
	})
	var b strings.Builder
	fmt.Fprintf(&b, "<b>Privacy brief · %d</b>", kept)
	for _, it := range items[:kept] {
		b.WriteString("\n" + telegramBriefLine(it))
	}
	return b.String(), kept
}

// telegramEndpoint 拼出 sendMessage 地址。base_url 留空时用官方 API，
// 非空时用于自建 Bot API 反代（国内网络下的常见需求）。
func telegramEndpoint(cfg map[string]any) (string, error) {
	base := cfgString(cfg, "base_url")
	if base == "" {
		base = "https://api.telegram.org"
	}
	base = strings.TrimSuffix(base, "/")
	token := cfgString(cfg, "bot_token")
	raw := base + "/bot" + token + "/sendMessage"
	u, err := url.Parse(raw)
	if err != nil {
		// 不透传 err：地址里含 Bot Token，且此时连 addr 都不该回显。
		return "", fmt.Errorf("拼接 API 地址失败（API 地址：%s）", redactRequestTarget(base))
	}
	return u.String(), nil
}

// telegramHTML 渲染 HTML 正文，返回正文与实际写入的条目数（见 Channel.Send）。
func telegramHTML(m Message) (string, int) {
	var b strings.Builder
	b.WriteString("<b>" + telegramEscape(markdownTitle(m)) + "</b>\n")
	if m.Batch {
		// Telegram 的上限按 UTF-16 代码单元计量，所以打包也按 utf16Size 计量。
		footer := telegramFooter(m.HomeURL, "在平台中查看全部")
		// 按实际写入消息的转义后整行（含前导换行）计预算：若按未转义原文计量，
		// 含大量 HTML 元字符的摘要转义后可能超出预算，导致 TruncateHTMLUTF16 截断本已计入发送的条目。
		kept := packItemCount(m.Items, telegramTextLimit, telegramReservedUnits, footer, utf16Size, func(it Item, idx int) string {
			return "\n" + telegramEscape(telegramBatchLine(it, idx+1))
		})
		items := m.Items[:kept]
		b.Reset()
		b.WriteString("<b>" + telegramEscape(telegramBatchTitle(m, items, len(m.Items))) + "</b>")
		for i, it := range items {
			b.WriteString("\n" + telegramEscape(telegramBatchLine(it, i+1)))
		}
		return telegramFit(b.String(), footer), kept
	}
	if len(m.Items) == 0 {
		return b.String(), 0
	}
	it := m.Items[0]
	if it.IsStatusChange() {
		b.WriteString(fmt.Sprintf("\n<b>状态变更</b>：%s → %s",
			telegramEscape(StatusLabel(it.FromStatus)), telegramEscape(StatusLabel(it.ToStatus))))
	}
	if it.VulnClass != "" && it.VulnClass != it.Title() {
		b.WriteString("\n<b>类型</b>：" + telegramEscape(OneLine(it.VulnClass, 0)))
	}
	if a := OneLine(assetLine(it.Assets, maxAssetsShown), 0); a != "" {
		b.WriteString("\n<b>资产</b>：" + telegramEscape(a))
	}
	if s := OneLine(it.Summary, maxSummaryRunes); s != "" {
		b.WriteString("\n<b>摘要</b>：" + telegramEscape(s))
	}
	footer := telegramFooter(it.DetailURL, "查看详情")
	return telegramFit(b.String(), footer), 1
}

// The escaped body uses only non-nested bold tags. TruncateHTMLUTF16 avoids
// partial tags and entities, but a cut can still leave a complete <b> open.
func telegramFit(body, footer string) string {
	budget := telegramTextLimit - utf16Size(footer)
	cut := TruncateHTMLUTF16(body, budget)
	if open := strings.LastIndex(cut, "<b>"); open > strings.LastIndex(cut, "</b>") {
		if open == 0 {
			// The title alone exceeds the budget. Leave room to close it.
			cut = TruncateHTMLUTF16(body, budget-utf16Size("</b>")) + "</b>"
		} else {
			// Omit a partial field label and its leading newline.
			cut = strings.TrimSuffix(cut[:open], "\n")
		}
	}
	return cut + footer
}

// telegramReservedUnits 预留给消息标题与可能出现的截断提示（按 UTF-16 代码单元计）。
const telegramReservedUnits = 160

// Keep the link whole or omit it if it would crowd out the message header.
// Decide before packing so an omitted link doesn't displace digest items.
func telegramFooter(url, label string) string {
	if url == "" {
		return ""
	}
	footer := fmt.Sprintf("\n\n<a href=\"%s\">%s</a>", telegramEscapeAttr(url), label)
	if utf16Size(footer) > telegramTextLimit-telegramReservedUnits {
		return ""
	}
	return footer
}

// telegramBatchLine 渲染汇总里的一条（未转义，由调用方统一转义）。
// 统一拍平成单行，防止不可信的标题或资产包含换行符伪造多条汇总条目。
func telegramBatchLine(it Item, idx int) string {
	return OneLine(telegramBatchLineRaw(it, idx), 0)
}

func telegramBatchLineRaw(it Item, idx int) string {
	if a := assetLine(it.Assets, maxAssetsShown); a != "" {
		return fmt.Sprintf("%d. %s — %s", idx, withSeverity("%s · %s", it.Severity, it.Title()), a)
	}
	return fmt.Sprintf("%d. %s", idx, withSeverity("%s · %s", it.Severity, it.Title()))
}

// telegramBatchTitle 渲染汇总消息的标题行。条数用的是**本条实际包含**的条数，
// 而不是本批总数——否则读者会以为消息头写的数字就是全部。
func telegramBatchTitle(m Message, items []Item, total int) string {
	title := fmt.Sprintf("漏洞汇总 · 共 %d 条", total)
	if extra := total - len(items); extra > 0 {
		title += fmt.Sprintf("（显示前 %d 条，其余 %d 条下一条继续）", len(items), extra)
	}
	if m.WindowMinutes > 0 {
		title = fmt.Sprintf("近 %d 分钟 · %s", m.WindowMinutes, title)
	}
	return title
}

// telegramEscape 转义 HTML 文本内容。
// Telegram 只认这三种实体，转义后 &amp; 之类的已有实体会被二次转义——这正是
// 期望行为：我们要显示的是原始字符，不是让用户注入 HTML。
func telegramEscape(s string) string {
	s = strings.ReplaceAll(s, "&", "&amp;")
	s = strings.ReplaceAll(s, "<", "&lt;")
	s = strings.ReplaceAll(s, ">", "&gt;")
	return s
}

// telegramEscapeAttr 转义 HTML 属性值。在文本转义之外还要处理引号——
// URL 里带引号会提前闭合 href 属性，把后面的内容变成注入点。
func telegramEscapeAttr(s string) string {
	s = telegramEscape(s)
	s = strings.ReplaceAll(s, "\"", "&quot;")
	return s
}
