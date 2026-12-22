// Package report renders a deliverable Markdown report from the exploration
// graph: confirmed findings (with severity/evidence) (docs §15 P5).
package report

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"github.com/Autumn-27/artex/db"
)

// Input bundles what the report needs.
type Input struct {
	Title           string
	Goal            string
	GeneratedAt     time.Time
	AssetCounts     map[string]int
	Findings        []*db.Node
	FindingStatuses map[int64]string // optional node_id -> findings.status triage state
}

type findingView struct {
	VulnClass string
	Name      string
	Severity  string
	Summary   string
	PoC       string
	Status    string
}

func parseFinding(n *db.Node) findingView {
	var p struct {
		VulnClass string `json:"vulnclass"`
		Name      string `json:"name"`
		Severity  string `json:"severity"`
		Summary   string `json:"summary"`
		Status    string `json:"status"`
		Evidence  struct {
			PoC string `json:"poc"`
		} `json:"evidence"`
	}
	_ = json.Unmarshal(n.Payload, &p)
	return findingView{p.VulnClass, p.Name, p.Severity, p.Summary, p.Evidence.PoC, p.Status}
}

// Severity ordering delegates to db.SeverityRank (critical=4 > high=3 > medium=2 > low=1 > unknown/empty=0).

// Markdown renders the report.
func Markdown(in Input) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# 渗透测试报告 — %s\n\n", singleLineMarkdown(nz(in.Title, "未命名任务")))
	fmt.Fprintf(&b, "- **任务目标**：%s\n", singleLineMarkdown(nz(in.Goal, "（未指定）")))
	fmt.Fprintf(&b, "- **生成时间**：%s\n\n", in.GeneratedAt.Format("2006-01-02 15:04:05"))

	fs := make([]findingView, 0, len(in.Findings))
	excluded := 0
	for _, n := range in.Findings {
		v := parseFinding(n)
		status := v.Status
		if s, ok := in.FindingStatuses[n.ID]; ok && strings.TrimSpace(s) != "" {
			status = s
		}
		if db.IsExcludedTriageStatus(status) {
			excluded++
			continue
		}
		fs = append(fs, v)
	}

	// summary
	fmt.Fprintf(&b, "## 摘要\n\n")
	fmt.Fprintf(&b, "- 确认发现：**%d** 个\n", len(fs))
	if excluded > 0 {
		fmt.Fprintf(&b, "- 研判已排除（误报/重复/忽略）：%d 个\n", excluded)
	}
	fmt.Fprintf(&b, "- 资产：")
	var types []string
	for t := range in.AssetCounts {
		types = append(types, t)
	}
	sort.Strings(types)
	for i, t := range types {
		if i > 0 {
			b.WriteString("、")
		}
		fmt.Fprintf(&b, "%s %d", t, in.AssetCounts[t])
	}
	b.WriteString("\n\n")

	// findings
	fmt.Fprintf(&b, "## 发现\n\n")
	if len(fs) == 0 {
		b.WriteString("_本次未确认漏洞。_\n\n")
	} else {
		sort.SliceStable(fs, func(i, j int) bool { return db.SeverityRank(fs[i].Severity) > db.SeverityRank(fs[j].Severity) })
		for i, f := range fs {
			fmt.Fprintf(&b, "### %d. [%s] %s\n\n", i+1, strings.ToUpper(singleLineMarkdown(nz(f.Severity, "info"))), singleLineMarkdown(nz(f.Name, nz(f.VulnClass, "未分类"))))
			fmt.Fprintf(&b, "%s\n\n", nz(f.Summary, ""))
			if f.PoC != "" {
				b.WriteString("**PoC / 证据：**\n\n")
				writeFencedEvidence(&b, f.PoC)
			}
		}
	}

	return b.String()
}

// Use a fence longer than every backtick run in the evidence, so captured text
// cannot close the code block and become report structure.
func writeFencedEvidence(b *strings.Builder, evidence string) {
	_ = writeFencedEvidenceTo(b, evidence)
}

func writeFencedEvidenceTo(w io.Writer, evidence string) error {
	longest, run := 2, 0
	for i := 0; i < len(evidence); i++ {
		if evidence[i] == '`' {
			run++
			if run > longest {
				longest = run
			}
		} else {
			run = 0
		}
	}
	fence := strings.Repeat("`", longest+1)
	_, err := fmt.Fprintf(w, "%s\n%s\n%s\n\n", fence, evidence, fence)
	return err
}

func nz(s, d string) string {
	if strings.TrimSpace(s) == "" {
		return d
	}
	return s
}
