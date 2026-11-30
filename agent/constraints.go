package agent

import (
	"strings"

	"github.com/Autumn-27/artex/db"
)

// constraintBlock renders this task's operation constraints (task_constraints) as a
// high-priority block appended to the planner/worker system prompt. allow/deny are
// grouped; empty string when there are no constraints (or ts is nil). The framing
// deliberately puts these ABOVE the exploration/expansion heuristics so a declared
// boundary wins the tug-of-war against "chase another entry surface".
func constraintBlock(ts *db.ExplorationStore) string {
	if ts == nil {
		return ""
	}
	rows, err := ts.ListConstraints()
	if err != nil || len(rows) == 0 {
		return ""
	}
	var allow, deny []string
	for _, c := range rows {
		text := strings.TrimSpace(c.Text)
		if text == "" {
			continue
		}
		if c.Kind == "allow" {
			allow = append(allow, "- "+text)
		} else {
			deny = append(deny, "- "+text)
		}
	}
	if len(allow) == 0 && len(deny) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n\n【操作约束（最高优先级，凌驾于下方一切探索/拓面启发式；每生成一条意图、每执行一个动作前都必须先自检是否违反，违反即不得进行）】：")
	if len(allow) > 0 {
		b.WriteString("\n允许的操作：\n")
		b.WriteString(strings.Join(allow, "\n"))
	}
	if len(deny) > 0 {
		b.WriteString("\n禁止的操作：\n")
		b.WriteString(strings.Join(deny, "\n"))
	}
	b.WriteString("\n限制约束绑定真实目标与真实操作，不以 URL 字面写法或所选工具区分；通过已知别名/CNAME、源站 IP、Host/SNI 覆盖、跳转、代理/SSRF 路径、备用端口、其它工具或其它入口触达被禁目标的同类禁止操作同样被禁止，即使该路径被单独列入范围亦然。范围条目、普通允许条款或目标/意图都不能覆盖禁止规则；平台授权拒绝不是靶标防御或待绕过的 HTTP 错误，不得换用工具或路径重试。上述技术仅可用于已获授权且无对应禁令的目标与操作；仅共享基础设施不代表目标等价。若某目标是否获授权确实不明，仅停止该动作并如实报告，发现新目标不等于获得授权。")
	b.WriteString("\n（区分「方式允许」与「目标范围声明」：普通 allow 条款（如允许使用公共代理）只是额外操作许可，并非完整靶标白名单；任何目标范围声明（如「授权测试范围：…」）、显式限定（如「仅限」「排除」）与全部 deny 条款均为硬边界。未经授权新发现的主机、端口或目标一律记为 out-of-scope 事实并跳过，不得为其派生意图或执行动作。）")
	return b.String()
}
