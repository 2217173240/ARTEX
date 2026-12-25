package db

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// InterceptRule is one row of intercept_rules.
type InterceptRule struct {
	ID             int64     `json:"id"`
	Name           string    `json:"name"`
	Enabled        bool      `json:"enabled"`
	Priority       int       `json:"priority"`
	MatchTarget    string    `json:"match_target"`
	MatchType      string    `json:"match_type"`
	Pattern        string    `json:"pattern"`
	Action         string    `json:"action"`
	Message        string    `json:"message"`
	TimeoutEnabled bool      `json:"timeout_enabled"`
	TimeoutSeconds int       `json:"timeout_seconds"`
	TimeoutAction  string    `json:"timeout_action"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// InterceptPending is one row of intercept_pending.
type InterceptPending struct {
	ID             int64           `json:"id"`
	RuleID         *int64          `json:"rule_id"`
	ConversationID *int64          `json:"conversation_id"`
	TaskID         *string         `json:"task_id"`
	AgentName      string          `json:"agent_name"`
	ToolName       string          `json:"tool_name"`
	ToolInput      json.RawMessage `json:"tool_input"`
	Status         string          `json:"status"`
	DecisionSource string          `json:"decision_source"`
	Reason         string          `json:"reason"` // 规则 message 或模型判定理由(前缀 [模型])
	TimeoutEnabled bool            `json:"timeout_enabled"`
	TimeoutSeconds int             `json:"timeout_seconds"`
	DecidedAt      *time.Time      `json:"decided_at"`
	CreatedAt      time.Time       `json:"created_at"`
}

const interceptRuleCols = `id, name, enabled, priority, match_target, match_type, pattern, action, message, timeout_enabled, timeout_seconds, timeout_action, created_at, updated_at`

func scanInterceptRule(row interface{ Scan(...any) error }) (InterceptRule, error) {
	var r InterceptRule
	err := row.Scan(&r.ID, &r.Name, &r.Enabled, &r.Priority,
		&r.MatchTarget, &r.MatchType, &r.Pattern, &r.Action, &r.Message,
		&r.TimeoutEnabled, &r.TimeoutSeconds, &r.TimeoutAction,
		&r.CreatedAt, &r.UpdatedAt)
	return r, err
}

// ListInterceptRules returns all rules ordered by priority DESC then id.
func (d *DB) ListInterceptRules() ([]InterceptRule, error) {
	rows, err := d.Query(`SELECT ` + interceptRuleCols + ` FROM intercept_rules ORDER BY priority DESC, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []InterceptRule
	for rows.Next() {
		r, err := scanInterceptRule(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// CreateInterceptRule inserts a new rule.
func (d *DB) CreateInterceptRule(name, matchTarget, matchType, pattern, action, message string, priority int, enabled bool, timeoutEnabled bool, timeoutSeconds int, timeoutAction string) (InterceptRule, error) {
	row := d.QueryRow(`
INSERT INTO intercept_rules(name, enabled, priority, match_target, match_type, pattern, action, message, timeout_enabled, timeout_seconds, timeout_action)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
RETURNING `+interceptRuleCols,
		name, enabled, priority, matchTarget, matchType, pattern, action, message, timeoutEnabled, timeoutSeconds, timeoutAction)
	return scanInterceptRule(row)
}

// UpdateInterceptRule replaces all editable fields of an existing rule.
func (d *DB) UpdateInterceptRule(id int64, name, matchTarget, matchType, pattern, action, message string, priority int, enabled bool, timeoutEnabled bool, timeoutSeconds int, timeoutAction string) (InterceptRule, error) {
	row := d.QueryRow(`
UPDATE intercept_rules
   SET name=$2, enabled=$3, priority=$4, match_target=$5,
       match_type=$6, pattern=$7, action=$8, message=$9,
       timeout_enabled=$10, timeout_seconds=$11, timeout_action=$12
WHERE id=$1
RETURNING `+interceptRuleCols,
		id, name, enabled, priority, matchTarget, matchType, pattern, action, message, timeoutEnabled, timeoutSeconds, timeoutAction)
	return scanInterceptRule(row)
}

// DeleteInterceptRule removes a rule.
func (d *DB) DeleteInterceptRule(id int64) error {
	_, err := d.Exec(`DELETE FROM intercept_rules WHERE id=$1`, id)
	return err
}

// ToggleInterceptRule flips the enabled state of a rule.
func (d *DB) ToggleInterceptRule(id int64, enabled bool) error {
	_, err := d.Exec(`UPDATE intercept_rules SET enabled=$2 WHERE id=$1`, id, enabled)
	return err
}

// CreateInterceptPending inserts a pending approval record and returns its ID.
// convID == 0 → conversation_id stored as NULL (background task).
// taskID == "" → task_id stored as NULL.
func (d *DB) CreateInterceptPending(ruleID, convID int64, taskID, agentName, toolName string, input []byte, reason string, audits ...*InterceptAudit) (int64, error) {
	var convIDPtr *int64
	if convID != 0 {
		convIDPtr = &convID
	}
	var taskIDPtr *string
	if taskID != "" {
		taskIDPtr = &taskID
	}
	// ruleID == 0 → NULL: the LLM fallback judge has no owning rule.
	var ruleIDPtr *int64
	if ruleID != 0 {
		ruleIDPtr = &ruleID
	}
	var id int64
	err := d.QueryRow(`
INSERT INTO intercept_pending(rule_id, conversation_id, task_id, agent_name, tool_name, tool_input, reason, decision_source, audit)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9) RETURNING id`,
		ruleIDPtr, convIDPtr, taskIDPtr, interceptText(agentName), interceptText(toolName), interceptInput(input), interceptText(reason), interceptSource(ruleID, reason), firstAudit(audits)).Scan(&id)
	return id, err
}

// DecideInterceptPending updates a pending record's status (allowed/denied/timeout).
func (d *DB) DecideInterceptPending(id int64, status string) error {
	_, err := d.Exec(`UPDATE intercept_pending SET status=$2, decided_at=NOW() WHERE id=$1`, id, status)
	return err
}

// CreateDecidedIntercept inserts an intercept_pending row ALREADY in a final state
// (status = 'allowed' | 'denied'), decided_at stamped now. Used to log allow/deny
// rule matches for observability — they don't block and need no user action, so unlike
// CreateInterceptPending (which starts 'pending') this records the outcome directly.
func (d *DB) CreateDecidedIntercept(ruleID, convID int64, taskID, agentName, toolName string, input []byte, status, reason string, audits ...*InterceptAudit) (int64, error) {
	var convIDPtr *int64
	if convID != 0 {
		convIDPtr = &convID
	}
	var taskIDPtr *string
	if taskID != "" {
		taskIDPtr = &taskID
	}
	// ruleID == 0 → NULL: the LLM fallback judge has no owning rule.
	var ruleIDPtr *int64
	if ruleID != 0 {
		ruleIDPtr = &ruleID
	}
	var id int64
	err := d.QueryRow(`
INSERT INTO intercept_pending(rule_id, conversation_id, task_id, agent_name, tool_name, tool_input, status, reason, decided_at, decision_source, audit)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, NOW(), $9, $10) RETURNING id`,
		ruleIDPtr, convIDPtr, taskIDPtr, interceptText(agentName), interceptText(toolName), interceptInput(input), status, interceptText(reason), interceptSource(ruleID, reason), firstAudit(audits)).Scan(&id)
	return id, err
}

const interceptTimeoutCols = `CASE WHEN ip.rule_id IS NOT NULL THEN COALESCE(ir.timeout_enabled, FALSE) ELSE TRUE END AS timeout_enabled,
       CASE WHEN ip.rule_id IS NOT NULL THEN COALESCE(ir.timeout_seconds, 0)
            ELSE COALESCE((SELECT CASE WHEN btrim(value) ~ '^[0-9]{1,9}$' AND btrim(value)::int > 0 THEN btrim(value)::int ELSE 60 END FROM settings WHERE key='llm_judge_ask_timeout_seconds'), 60)
       END AS timeout_seconds`

const interceptPendingCols = `ip.id, ip.rule_id, ip.conversation_id, ip.task_id, ip.agent_name, ip.tool_name, ip.tool_input, ip.status, ip.reason, ip.decided_at, ip.created_at, ip.decision_source, ` + interceptTimeoutCols

func scanInterceptPending(s interface{ Scan(...any) error }, p *InterceptPending) error {
	return s.Scan(&p.ID, &p.RuleID, &p.ConversationID, &p.TaskID, &p.AgentName,
		&p.ToolName, &p.ToolInput, &p.Status, &p.Reason, &p.DecidedAt, &p.CreatedAt, &p.DecisionSource,
		&p.TimeoutEnabled, &p.TimeoutSeconds)
}

// ListPendingIntercepts returns all unresolved approval requests, newest first.
func (d *DB) ListPendingIntercepts() ([]InterceptPending, error) {
	rows, err := d.Query(`SELECT ` + interceptPendingCols + ` FROM intercept_pending ip LEFT JOIN intercept_rules ir ON ir.id = ip.rule_id WHERE ip.status='pending' ORDER BY ip.created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []InterceptPending
	for rows.Next() {
		var p InterceptPending
		if err := scanInterceptPending(rows, &p); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// GetInterceptPending returns one pending record (nil if absent).
func (d *DB) GetInterceptPending(id int64) (*InterceptPending, error) {
	var p InterceptPending
	err := scanInterceptPending(
		d.QueryRow(`SELECT `+interceptPendingCols+` FROM intercept_pending ip LEFT JOIN intercept_rules ir ON ir.id = ip.rule_id WHERE ip.id=$1`, id),
		&p,
	)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return &p, err
}

// InterceptApprovalRow is intercept_pending enriched with conversation and rule info.
type InterceptApprovalRow struct {
	InterceptPending
	ConvTitle    string `json:"conv_title"`
	ConvAgentKey string `json:"conv_agent_key"`
	RuleName     string `json:"rule_name"`
}

func scanInterceptApprovalRow(rows interface{ Scan(...any) error }, r *InterceptApprovalRow) error {
	return rows.Scan(
		&r.ID, &r.RuleID, &r.ConversationID, &r.TaskID, &r.AgentName,
		&r.ToolName, &r.ToolInput, &r.Status, &r.Reason, &r.DecidedAt, &r.CreatedAt,
		&r.DecisionSource, &r.ConvTitle, &r.ConvAgentKey, &r.RuleName,
		&r.TimeoutEnabled, &r.TimeoutSeconds,
	)
}

// Historical human decisions retain their original rule/model metadata. Infer
// their final source only from the decision reasons written by Decide.
const approvalDecisionSource = `CASE
 WHEN (ip.status='allowed' AND ip.audit->>'decision_reason'='人工允许执行')
   OR (ip.status='denied' AND ip.audit->>'decision_reason'='人工拒绝执行') THEN 'manual'
 ELSE COALESCE(NULLIF(ip.decision_source,''), CASE
 WHEN ip.rule_id IS NOT NULL THEN 'rule'
 WHEN ip.reason LIKE '[模型]%' THEN 'model' ELSE 'unknown' END) END`

const approvalRowColumns = `ip.id, ip.rule_id, ip.conversation_id, ip.task_id, ip.agent_name,
       ip.tool_name, ip.tool_input, ip.status, ip.reason, ip.decided_at, ip.created_at, ` + approvalDecisionSource + `,
       COALESCE(c.title,'') AS conv_title,
       COALESCE(c.agent_key,'') AS conv_agent_key,
       COALESCE(ir.name,'') AS rule_name,
       ` + interceptTimeoutCols

const approvalRowJoins = `
FROM intercept_pending ip
LEFT JOIN conversations c ON c.id = ip.conversation_id
LEFT JOIN tasks t ON t.id::text = ip.task_id
LEFT JOIN intercept_rules ir ON ir.id = ip.rule_id`

const approvalRowSelect = `SELECT ` + approvalRowColumns + approvalRowJoins
const approvalRowSelectWithAudit = `SELECT ` + approvalRowColumns + `, ip.audit` + approvalRowJoins

func interceptSource(ruleID int64, reason string) string {
	if ruleID != 0 {
		return "rule"
	}
	if strings.HasPrefix(reason, "[模型]") {
		return "model"
	}
	return "unknown"
}

func firstAudit(audits []*InterceptAudit) any {
	if len(audits) == 0 || audits[0] == nil {
		return nil
	}
	raw, err := json.Marshal(audits[0])
	if err != nil {
		return nil
	}
	return interceptJSON(raw)
}

// interceptText makes a string safe for a text column of the approval tables.
// A NUL becomes U+FFFD instead of being dropped as utf8Clean does, so two
// values that differed only by a NUL remain distinct when displayed.
func interceptText(s string) string {
	return utf8Clean(strings.ReplaceAll(s, "\x00", "\ufffd"))
}

// interceptInput is interceptJSON for the input of a tool call, {} when empty.
func interceptInput(input []byte) []byte {
	if len(input) == 0 {
		return []byte("{}")
	}
	return interceptJSON(input)
}

// interceptJSON makes JSON safe for a jsonb column. The input of a tool call is
// kept as the model wrote it, and jsonb refuses more than the NUL jsonbClean
// removes: a lone surrogate escape and invalid UTF-8. Decoding turns both into
// U+FFFD. What is not valid JSON is left for the database to refuse.
func interceptJSON(raw []byte) []byte {
	if json.Valid(raw) {
		var v any
		d := json.NewDecoder(bytes.NewReader(raw))
		d.UseNumber()
		if d.Decode(&v) == nil {
			if clean, err := json.Marshal(v); err == nil {
				raw = clean
			}
		}
	}
	return jsonbClean(raw)
}

func scanInterceptApprovalItem(rows *sql.Rows) (InterceptApprovalRow, error) {
	var r InterceptApprovalRow
	err := scanInterceptApprovalRow(rows, &r)
	return r, err
}

// ListAllIntercepts returns up to limit intercept_pending rows (newest first)
// joined with conversation and rule info.
func (d *DB) ListAllIntercepts(limit int) ([]InterceptApprovalRow, error) {
	return queryList(d, scanInterceptApprovalItem, approvalRowSelect+` ORDER BY ip.created_at DESC LIMIT $1`, limit)
}

// InterceptApprovalFilter combines exact filters with literal substring search.
// Date bounds are UTC instants: CreatedFrom is inclusive, CreatedTo exclusive.
// Empty fields include all values.
type InterceptApprovalFilter struct {
	Status         string
	DecisionSource string
	Search         string
	CreatedFrom    *time.Time
	CreatedTo      *time.Time
}

// ValidateInterceptSearch trims and validates the bounded search contract for
// HTTP and direct store callers. A leading # denotes an exact positive row ID.
func ValidateInterceptSearch(search string) (string, error) {
	search = strings.TrimSpace(search)
	if !utf8.ValidString(search) || utf8.RuneCountInString(search) > 200 {
		return search, fmt.Errorf("q 必须是最多 200 个字符的有效文本")
	}
	if strings.HasPrefix(search, "#") {
		digits := strings.TrimPrefix(search, "#")
		if digits == "" || digits[0] < '1' || digits[0] > '9' {
			return search, fmt.Errorf("审批编号必须为 # 后接正整数")
		}
		for _, digit := range digits {
			if digit < '0' || digit > '9' {
				return search, fmt.Errorf("审批编号必须为 # 后接正整数")
			}
		}
		if _, err := strconv.ParseInt(digits, 10, 64); err != nil {
			return search, fmt.Errorf("审批编号必须为 # 后接正整数")
		}
	}
	return search, nil
}

// ListAllInterceptsPage returns one 1-based page and the total matching count.
func (d *DB) ListAllInterceptsPage(page, size int, filter InterceptApprovalFilter) ([]InterceptApprovalRow, int, error) {
	return d.listInterceptsPage("", page, size, filter)
}

// ListTaskIntercepts returns all intercept_pending rows for a specific task (newest first).
func (d *DB) ListTaskIntercepts(taskID string) ([]InterceptApprovalRow, error) {
	return queryList(d, scanInterceptApprovalItem, approvalRowSelect+` WHERE ip.task_id=$1 ORDER BY ip.created_at DESC`, taskID)
}

// ListTaskInterceptsPage is the paginated variant of ListTaskIntercepts.
func (d *DB) ListTaskInterceptsPage(taskID string, page, size int, filter InterceptApprovalFilter) ([]InterceptApprovalRow, int, error) {
	return d.listInterceptsPage(taskID, page, size, filter)
}

const interceptExactCountCap = 10000

func (d *DB) listInterceptsPage(taskID string, page, size int, filter InterceptApprovalFilter) ([]InterceptApprovalRow, int, error) {
	return d.listInterceptsPageWithCap(taskID, page, size, filter, interceptExactCountCap)
}

func (d *DB) listInterceptsPageWithCap(taskID string, page, size int, filter InterceptApprovalFilter, exactCap int) ([]InterceptApprovalRow, int, error) {
	if page < 1 {
		page = 1
	}
	if size <= 0 {
		size = 20
	}
	if size > 100 {
		size = 100
	}
	if exactCap <= 0 {
		exactCap = interceptExactCountCap
	}
	offset := (page - 1) * size
	search, err := ValidateInterceptSearch(filter.Search)
	if err != nil {
		return nil, 0, err
	}

	conditions := []string{}
	args := []any{}
	add := func(column, value string) {
		if value != "" {
			args = append(args, value)
			conditions = append(conditions, column+"=$"+fmt.Sprint(len(args)))
		}
	}
	add("ip.task_id", taskID)
	add("ip.status", filter.Status)
	add(approvalDecisionSource, filter.DecisionSource)
	if filter.CreatedFrom != nil {
		args = append(args, filter.CreatedFrom.UTC())
		conditions = append(conditions, "ip.created_at >= $"+fmt.Sprint(len(args)))
	}
	if filter.CreatedTo != nil {
		args = append(args, filter.CreatedTo.UTC())
		conditions = append(conditions, "ip.created_at < $"+fmt.Sprint(len(args)))
	}
	if strings.HasPrefix(search, "#") {
		id, _ := strconv.ParseInt(search[1:], 10, 64) // validated above
		args = append(args, id)
		conditions = append(conditions, "ip.id=$"+fmt.Sprint(len(args)))
	} else if search != "" {
		// Escape the explicit LIKE escape character before SQL wildcards so
		// %, _ and backslash remain literal characters in the user's query.
		args = append(args, likeContains(search))
		like := "$" + fmt.Sprint(len(args)) + ` ESCAPE E'\\'`
		columns := []string{
			"ip.id::text", "ip.conversation_id::text", "ip.task_id", "ip.agent_name",
			"ip.tool_name", "ip.tool_input::text", "ip.reason", "ip.audit::text",
			"c.title", "c.agent_key", "t.name", "t.description", "t.goal", "ir.name",
		}
		matches := make([]string, 0, len(columns))
		for _, column := range columns {
			matches = append(matches, column+" ILIKE "+like)
		}
		conditions = append(conditions, "("+strings.Join(matches, " OR ")+")")
	}
	where := ""
	if len(conditions) > 0 {
		where = " WHERE " + strings.Join(conditions, " AND ")
	}

	limitArg := len(args) + 1
	offsetArg := limitArg + 1
	dataQ := approvalRowSelect + where +
		" ORDER BY ip.created_at DESC, ip.id DESC LIMIT $" + fmt.Sprint(limitArg) +
		" OFFSET $" + fmt.Sprint(offsetArg)
	queryArgs := append(append([]any(nil), args...), size+1, offset)
	rows, err := d.Query(dataQ, queryArgs...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []InterceptApprovalRow{}
	for rows.Next() {
		var r InterceptApprovalRow
		if err := scanInterceptApprovalRow(rows, &r); err != nil {
			return nil, 0, err
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}

	hasMore := len(out) > size
	if hasMore {
		out = out[:size]
	}
	if !hasMore && (len(out) > 0 || offset == 0) {
		return out, offset + len(out), nil
	}

	var total int
	boundedCountQ := "SELECT COUNT(*) FROM (SELECT 1 " + approvalRowJoins + where + " LIMIT " + strconv.Itoa(exactCap+1) + ") sub"
	if err := d.QueryRow(boundedCountQ, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	if total <= exactCap {
		return out, total, nil
	}

	minTotal := offset + len(out)
	if hasMore {
		minTotal++
	}
	if exactCap+1 > minTotal {
		minTotal = exactCap + 1
	}
	var est int64
	err = d.QueryRow(`SELECT COALESCE(NULLIF(pg_stat_get_live_tuples('intercept_pending'::regclass), 0), GREATEST(reltuples::bigint, 0), 0) FROM pg_class WHERE oid = 'intercept_pending'::regclass`).Scan(&est)
	if err != nil || est < int64(minTotal) {
		return out, minTotal, nil
	}
	const maxInt = int(^uint(0) >> 1)
	if est > int64(maxInt) {
		return out, maxInt, nil
	}
	return out, int(est), nil
}
