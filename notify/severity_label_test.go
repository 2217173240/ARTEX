package notify

import (
	"strings"
	"testing"
)

func TestSeverityLabelTable(t *testing.T) {
	cases := map[string]string{
		"critical": "🔴 严重",
		"high":     "🟠 高危",
		"medium":   "🟡 中危",
		"low":      "🔵 低危",
		"info":     "⚪ 信息",
		"":         "",
		"  ":       "",
		"weird":    "weird",
	}
	for sev, want := range cases {
		if got := SeverityLabel(sev); got != want {
			t.Errorf("SeverityLabel(%q) = %q, want %q", sev, got, want)
		}
	}
}

func TestTitleWithoutSeverityHasNoEmptyBrackets(t *testing.T) {
	const name = "Exposed debug endpoint"
	cases := []struct {
		sev        string
		wantTitle  string
		wantPrefix string
	}{
		{"", name, ""},
		{"weird", "[weird] " + name, "weird · "},
		{"info", "[⚪ 信息] " + name, "⚪ 信息 · "},
		{"high", "[🟠 高危] " + name, "🟠 高危 · "},
	}
	for _, c := range cases {
		it := Item{Severity: c.sev, Name: name, Summary: "s"}
		single := Message{Items: []Item{it}}

		if got := markdownTitle(single); got != c.wantTitle {
			t.Errorf("sev %q: markdownTitle = %q, want %q", c.sev, got, c.wantTitle)
		}
		if got := htmlTitle(single); got != c.wantTitle {
			t.Errorf("sev %q: email subject = %q, want %q", c.sev, got, c.wantTitle)
		}

		esc := markdownText(name, 0)
		lines := map[string][2]string{
			"telegram digest": {telegramBatchLine(it, 1), "1. " + c.wantPrefix + name},
			"feishu single":   {strings.SplitN(feishuItemLines(it), "\n", 2)[0], "**" + c.wantPrefix + esc + "**"},
			"feishu digest":   {feishuBatchLine(it, 1), "**1. " + c.wantPrefix + esc + "**"},
		}
		var b strings.Builder
		writeItem(&b, it, "1. ", false)
		lines["markdown digest"] = [2]string{strings.SplitN(b.String(), "\n", 2)[0], "1. **" + c.wantPrefix + esc + "**"}
		for where, gw := range lines {
			if !strings.HasPrefix(gw[0], gw[1]) {
				t.Errorf("sev %q: %s line = %q, want prefix %q", c.sev, where, gw[0], gw[1])
			}
		}

		html := htmlItem(it, true)
		heading := htmlEscape(name)
		if c.wantPrefix != "" {
			heading = htmlEscape(strings.TrimSuffix(c.wantPrefix, " · ")) + " &middot; " + heading
		}
		wantHTML := `<div style="font-weight:600;">` + heading + `</div>`
		if !strings.Contains(html, wantHTML) {
			t.Errorf("sev %q: email item heading missing %q in %q", c.sev, wantHTML, html)
		}

		for _, s := range []string{markdownTitle(single), html} {
			if strings.Contains(s, "[]") || strings.Contains(s, "[ ]") {
				t.Errorf("sev %q: empty brackets rendered: %q", c.sev, s)
			}
		}
	}
}

func TestDigestCountsListInfo(t *testing.T) {
	m := Message{Batch: true, Items: []Item{{Severity: "info", Name: "a"}, {Severity: "high", Name: "b"}}}
	body, _ := markdownBody(m, 0)
	if !strings.Contains(body, "🟠 高危 1 · ⚪ 信息 1") {
		t.Fatalf("markdown digest header should list High then Info, got:\n%s", body)
	}
	if html := htmlBody(m, 0); !strings.Contains(html, "⚪ 信息 1") {
		t.Fatalf("email digest header should list Info, got:\n%s", html)
	}
}

func TestMarkdownSeverityLabelIsEscaped(t *testing.T) {
	const sev = "[critical](https://evil.example) **x**"
	it := Item{Severity: sev, Name: "n", Summary: "s"}
	var b strings.Builder
	writeItem(&b, it, "", true)
	var d strings.Builder
	writeItem(&d, it, "1. ", false)
	outs := map[string]string{
		"markdown single": b.String(),
		"markdown digest": d.String(),
		"feishu single":   feishuItemLines(it),
		"feishu digest":   feishuBatchLine(it, 1),
	}
	for name, out := range outs {
		if strings.Contains(out, "[critical](") || strings.Contains(out, "**x**") {
			t.Errorf("%s: severity label is not escaped: %q", name, out)
		}
		if !strings.Contains(out, markdownText(sev, 0)) {
			t.Errorf("%s: escaped severity label missing: %q", name, out)
		}
	}
}

func TestMarkdownTitleSingleLinesUnknownSeverity(t *testing.T) {
	m := Message{Items: []Item{{Severity: "high\n*Status change*: Fake", Name: "Exposed endpoint"}}}
	title := markdownTitle(m)
	if strings.ContainsAny(title, "\r\n") {
		t.Fatalf("markdownTitle contains newline: %q", title)
	}
	if got := telegramBriefLine(Item{FindingID: 7, Severity: "info"}); got != "FindingID 7 · info" {
		t.Fatalf("telegramBriefLine info = %q", got)
	}
}
