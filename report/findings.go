package report

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"io"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Autumn-27/artex/db"
)

// 发现页「导出」用的渲染:把一批 findings 表行渲染成汇总 Markdown、单条 Markdown、
// 或 CSV。JSON 由 server 层直接用 DTO 序列化,不在此处。

// sortFindingsForExport 按严重等级降序、再按时间倒序排,与汇总报告的分组一致。
func sortFindingsForExport(fs []*db.DBFinding) {
	sort.SliceStable(fs, func(i, j int) bool {
		ri, rj := db.SeverityRank(fs[i].Severity), db.SeverityRank(fs[j].Severity)
		if ri != rj {
			return ri > rj // db.SeverityRank 越大越严重
		}
		return fs[i].CreatedAt.After(fs[j].CreatedAt)
	})
}

// findingTitle 取漏洞可读标题:名称 → 类别 → 「未分类」。
func findingTitle(f *db.DBFinding) string {
	return nz(f.Name, nz(f.VulnClass, "未分类"))
}

// FindingsMarkdown 把一批 findings 整合成一份汇总报告(摘要 + 按严重等级分组,
// 每条含类别/状态/所属任务/证据/详细报告)。
func FindingsMarkdown(fs []*db.DBFinding, generatedAt time.Time) string {
	var b strings.Builder
	_ = WriteFindingsMarkdown(&b, fs, generatedAt)
	return b.String()
}

// WriteFindingsMarkdown 把汇总报告直接写入 w,避免大导出时先拼整串再复制字节。
func WriteFindingsMarkdown(w io.Writer, fs []*db.DBFinding, generatedAt time.Time) error {
	items := append([]*db.DBFinding(nil), fs...)
	sortFindingsForExport(items)

	if _, err := io.WriteString(w, "# 漏洞发现汇总报告\n\n"); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "- **生成时间**：%s\n", generatedAt.Format("2006-01-02 15:04:05")); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "- **发现总数**：%d 个\n\n", len(items)); err != nil {
		return err
	}

	// 摘要:各严重等级计数（与 sortFindingsForExport 共用 db.SeverityRank）。
	counts := make([]int, 5)
	for _, f := range items {
		rank := db.SeverityRank(f.Severity)
		if rank < 0 || rank >= len(counts) {
			rank = 0
		}
		counts[rank]++
	}
	if _, err := io.WriteString(w, "## 摘要\n\n| 严重等级 | 数量 |\n| --- | --- |\n"); err != nil {
		return err
	}
	for _, s := range []struct{ key, label string }{
		{"critical", "严重"}, {"high", "高危"}, {"medium", "中危"}, {"low", "低危"},
	} {
		if _, err := fmt.Fprintf(w, "| %s | %d |\n", s.label, counts[db.SeverityRank(s.key)]); err != nil {
			return err
		}
	}
	if counts[0] > 0 {
		if _, err := fmt.Fprintf(w, "| 其他 / 未评级 | %d |\n", counts[0]); err != nil {
			return err
		}
	}
	if _, err := io.WriteString(w, "\n"); err != nil {
		return err
	}

	if len(items) == 0 {
		_, err := io.WriteString(w, "_无匹配的漏洞。_\n")
		return err
	}

	if _, err := io.WriteString(w, "## 漏洞明细\n\n"); err != nil {
		return err
	}
	for i, f := range items {
		if _, err := fmt.Fprintf(w, "### %d. [%s] %s\n\n", i+1, strings.ToUpper(singleLineMarkdown(nz(f.Severity, "info"))), singleLineMarkdown(findingTitle(f))); err != nil {
			return err
		}
		if f.VulnClass != "" {
			if _, err := fmt.Fprintf(w, "- **类别**：%s\n", singleLineMarkdown(f.VulnClass)); err != nil {
				return err
			}
		}
		if _, err := fmt.Fprintf(w, "- **状态**：%s\n", singleLineMarkdown(nz(f.Status, "pending"))); err != nil {
			return err
		}
		if desc := strings.TrimSpace(f.TaskDescription); desc != "" {
			if _, err := fmt.Fprintf(w, "- **所属任务**：%s\n", singleLineMarkdown(desc)); err != nil {
				return err
			}
		}
		if _, err := fmt.Fprintf(w, "- **发现时间**：%s\n\n", f.CreatedAt.Format("2006-01-02 15:04:05")); err != nil {
			return err
		}
		if s := strings.TrimSpace(f.Summary); s != "" {
			if _, err := fmt.Fprintf(w, "%s\n\n", s); err != nil {
				return err
			}
		}
		if e := strings.TrimSpace(f.Evidence); e != "" {
			if _, err := io.WriteString(w, "**证据：**\n\n"); err != nil {
				return err
			}
			if err := writeFencedEvidenceTo(w, e); err != nil {
				return err
			}
		}
		if rep := strings.TrimSpace(f.Report); rep != "" {
			if _, err := io.WriteString(w, "**详细报告：**\n\n"); err != nil {
				return err
			}
			if _, err := io.WriteString(w, rep); err != nil {
				return err
			}
			if _, err := io.WriteString(w, "\n\n"); err != nil {
				return err
			}
		}
		if err := writeFindingTrafficMarkdown(w, f, false); err != nil {
			return err
		}
		if _, err := io.WriteString(w, "---\n\n"); err != nil {
			return err
		}
	}
	return nil
}

// SingleFindingMarkdown 渲染单条漏洞为一份独立 Markdown(用于「一漏洞一文件」打包)。
func SingleFindingMarkdown(f *db.DBFinding, generatedAt time.Time) string {
	var b strings.Builder
	_ = WriteSingleFindingMarkdown(&b, f, generatedAt)
	return b.String()
}

// WriteSingleFindingMarkdown 把单条漏洞报告直接写入 w。
func WriteSingleFindingMarkdown(w io.Writer, f *db.DBFinding, generatedAt time.Time) error {
	if _, err := fmt.Fprintf(w, "# [%s] %s\n\n", strings.ToUpper(singleLineMarkdown(nz(f.Severity, "info"))), singleLineMarkdown(findingTitle(f))); err != nil {
		return err
	}
	if f.VulnClass != "" {
		if _, err := fmt.Fprintf(w, "- **类别**：%s\n", singleLineMarkdown(f.VulnClass)); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintf(w, "- **严重等级**：%s\n", singleLineMarkdown(nz(f.Severity, "info"))); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "- **状态**：%s\n", singleLineMarkdown(nz(f.Status, "pending"))); err != nil {
		return err
	}
	if desc := strings.TrimSpace(f.TaskDescription); desc != "" {
		if _, err := fmt.Fprintf(w, "- **所属任务**：%s\n", singleLineMarkdown(desc)); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintf(w, "- **发现时间**：%s\n", f.CreatedAt.Format("2006-01-02 15:04:05")); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "- **生成时间**：%s\n\n", generatedAt.Format("2006-01-02 15:04:05")); err != nil {
		return err
	}
	if s := strings.TrimSpace(f.Summary); s != "" {
		if _, err := fmt.Fprintf(w, "## 概述\n\n%s\n\n", s); err != nil {
			return err
		}
	}
	if e := strings.TrimSpace(f.Evidence); e != "" {
		if _, err := io.WriteString(w, "## 证据\n\n"); err != nil {
			return err
		}
		if err := writeFencedEvidenceTo(w, e); err != nil {
			return err
		}
	}
	if rep := strings.TrimSpace(f.Report); rep != "" {
		if _, err := io.WriteString(w, "## 详细报告\n\n"); err != nil {
			return err
		}
		if _, err := io.WriteString(w, rep); err != nil {
			return err
		}
		if _, err := io.WriteString(w, "\n"); err != nil {
			return err
		}
	}
	return writeFindingTrafficMarkdown(w, f, true)
}

func isSafeFilenameASCII(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '.' || b == '_' || b == '-'
}

func isSafeFilenameRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsMark(r) || unicode.IsNumber(r)
}

func appendSanitizedFilename(b *strings.Builder, s string, prevUnsafe *bool) {
	for i := 0; i < len(s); {
		if c := s[i]; c < utf8.RuneSelf {
			if isSafeFilenameASCII(c) {
				b.WriteByte(c)
				*prevUnsafe = false
			} else if !*prevUnsafe {
				b.WriteByte('_')
				*prevUnsafe = true
			}
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		i += size
		if unicode.Is(unicode.Bidi_Control, r) {
			continue
		}
		if isSafeFilenameRune(r) {
			b.WriteRune(r)
			*prevUnsafe = false
		} else if !*prevUnsafe {
			b.WriteByte('_')
			*prevUnsafe = true
		}
	}
}

// FindingFilename 为「一漏洞一文件」生成安全的 .md 文件名,形如
// `critical_SQL注入__123.md`。为真实 finding/case ID 保留字节预算，
// 去掉路径分隔符与危险双向控制符，保留国际文字及其组合符。
func FindingFilename(f *db.DBFinding) string {
	sev := nz(f.Severity, "info")
	title := findingTitle(f)
	suffix := "__" + strconv.FormatInt(f.ID, 10)
	var b strings.Builder
	b.Grow(len(sev) + len(title) + 24)
	prevUnsafe := false
	if f.ExportCaseID > 0 {
		b.WriteString("case_")
		b.WriteString(strconv.FormatInt(f.ExportCaseID, 10))
		b.WriteByte('_')
		suffix = ""
	}
	appendSanitizedFilename(&b, sev, &prevUnsafe)
	b.WriteByte('_')
	prevUnsafe = false
	appendSanitizedFilename(&b, title, &prevUnsafe)

	name := strings.TrimLeft(b.String(), "._")
	if f.ExportCaseID > 0 {
		name = strings.TrimRight(name, "._")
	}
	if name == "" {
		name = "finding_" + strconv.FormatInt(f.ID, 10)
	}
	// 防御性:再剥一层路径,杜绝 zip slip。
	name = path.Base(name)
	if budget := 120 - len(suffix); len(name) > budget {
		end := budget
		for !utf8.RuneStart(name[end]) {
			end--
		}
		name = name[:end]
		if f.ExportCaseID > 0 {
			name = strings.TrimRight(name, "._")
		}
	}
	if name == "" {
		name = "finding_" + strconv.FormatInt(f.ID, 10)
	}
	return name + suffix + ".md"
}

// FindingsCSV 把一批 findings 渲染成 CSV(带 UTF-8 BOM,便于 Excel 正确识别中文)。
// 不含大段 report/evidence 全文,只放摘要类字段;需要全文用 Markdown/JSON 导出。
func FindingsCSV(fs []*db.DBFinding) []byte {
	var buf bytes.Buffer
	buf.Grow(len(fs)*160 + 128)
	_ = WriteFindingsCSV(&buf, fs)
	return buf.Bytes()
}

// WriteFindingsCSV 把带 UTF-8 BOM 的 CSV 直接写入 w。
func WriteFindingsCSV(out io.Writer, fs []*db.DBFinding) error {
	items := append([]*db.DBFinding(nil), fs...)
	sortFindingsForExport(items)

	if _, err := io.WriteString(out, "\xEF\xBB\xBF"); err != nil {
		return err
	}
	w := csv.NewWriter(out)
	if err := w.Write([]string{"ID", "名称", "类别", "严重等级", "状态", "所属任务", "发现时间", "概述", "流量证据数量", "流量证据ID"}); err != nil {
		return err
	}
	row := make([]string, 10)
	for _, f := range items {
		if f.ExportCaseID > 0 {
			row[0] = "case:" + strconv.FormatInt(f.ExportCaseID, 10)
		} else {
			row[0] = strconv.FormatInt(f.ID, 10)
		}
		row[1] = csvCell(findingTitle(f))
		row[2] = csvCell(f.VulnClass)
		row[3] = csvCell(nz(f.Severity, "info"))
		row[4] = csvCell(nz(f.Status, "pending"))
		row[5] = csvCell(f.TaskDescription)
		row[6] = f.CreatedAt.Format("2006-01-02 15:04:05")
		row[7] = csvCell(strings.TrimSpace(f.Summary))
		row[8] = strconv.Itoa(len(f.TrafficBindings))
		row[9] = findingTrafficIDs(f)
		if err := w.Write(row); err != nil {
			return err
		}
	}
	w.Flush()
	return w.Error()
}

// isCSVNumber matches `^[+-]?(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)(?:[eE][+-]?[0-9]+)?$`.
func isCSVNumber(s string) bool {
	i := 0
	if i < len(s) && (s[i] == '+' || s[i] == '-') {
		i++
	}
	intDigits := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
		intDigits++
	}
	fracDigits := 0
	if i < len(s) && s[i] == '.' {
		i++
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			i++
			fracDigits++
		}
	}
	if intDigits == 0 && fracDigits == 0 {
		return false
	}
	if i < len(s) && (s[i] == 'e' || s[i] == 'E') {
		i++
		if i < len(s) && (s[i] == '+' || s[i] == '-') {
			i++
		}
		expDigits := 0
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			i++
			expDigits++
		}
		if expDigits == 0 {
			return false
		}
	}
	return i == len(s)
}

// CSV quoting preserves delimiters; an apostrophe prevents spreadsheet formula
// interpretation, including after leading whitespace or invisible controls.
func csvCell(s string) string {
	if len(s) == 0 {
		return s
	}
	i := 0
	for i < len(s) {
		if b := s[i]; b < utf8.RuneSelf {
			if b <= ' ' || b == 0x7f {
				i++
				continue
			}
			if (b == '=' || b == '+' || b == '-' || b == '@') && !isCSVNumber(s[i:]) {
				return "'" + s
			}
			break
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			i += size
			continue
		}
		if r == '＝' || r == '＋' || r == '－' || r == '＠' {
			return "'" + s
		}
		break
	}
	if s[0] == '\t' || s[0] == '\r' || s[0] == '\n' || s[0] == 0 {
		return "'" + s
	}
	return s
}

func findingTrafficIDs(f *db.DBFinding) string {
	n := len(f.TrafficBindings)
	if n == 0 {
		return ""
	}
	if n == 1 {
		return strconv.FormatInt(f.TrafficBindings[0].ID, 10)
	}
	var b strings.Builder
	b.Grow(n * 8)
	for i, binding := range f.TrafficBindings {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.FormatInt(binding.ID, 10))
	}
	return b.String()
}

var (
	inlineCodeReplacer = strings.NewReplacer("`", "%60", "\r", " ", "\n", " ")
	singleLineReplacer = strings.NewReplacer("\r\n", " ", "\r", " ", "\n", " ")
	crlfReplacer       = strings.NewReplacer("\r\n", "\n", "\r", "\n")
)

func escapeInlineCode(s string) string { return inlineCodeReplacer.Replace(s) }
func singleLineMarkdown(s string) string { return singleLineReplacer.Replace(s) }

func writeFindingTrafficMarkdown(out io.Writer, f *db.DBFinding, attachments bool) error {
	stale := f.Report != "" && f.EvidenceVersion != f.ReportEvidenceVersion
	if len(f.TrafficBindings) == 0 && !stale {
		return nil
	}
	if _, err := io.WriteString(out, "\n## 关联流量证据\n\n"); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(out, "证据版本：%d；绑定数量：%d。\n\n", f.EvidenceVersion, len(f.TrafficBindings)); err != nil {
		return err
	}
	if stale {
		if _, err := io.WriteString(out, "证据已变更，详细报告待更新。\n\n"); err != nil {
			return err
		}
	}
	for i, b := range f.TrafficBindings {
		if _, err := fmt.Fprintf(out, "%d. **证据 #%d · %s** — `%s %s`，状态码 %d\n", i+1, b.ID, singleLineMarkdown(b.Role), escapeInlineCode(b.Snapshot.Method), escapeInlineCode(b.Snapshot.URL), b.Snapshot.Status); err != nil {
			return err
		}
		if b.Note != "" {
			note := strings.ReplaceAll(crlfReplacer.Replace(b.Note), "\n", "\n   ")
			if _, err := fmt.Fprintf(out, "   %s\n", note); err != nil {
				return err
			}
		}
		if attachments {
			if _, err := fmt.Fprintf(out, "   [请求报文](evidence/%d/%d/request.http) · [响应报文](evidence/%d/%d/response.http)\n", f.ID, b.ID, f.ID, b.ID); err != nil {
				return err
			}
		}
	}
	_, err := io.WriteString(out, "\n")
	return err
}
