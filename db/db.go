// Package db is the PostgreSQL data source for ARTEX (取代旧 graph 单文件 SQLite)。
// 它打开连接、应用 schema、并 seed 内置 agent 与变量目录。
package db

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"math"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Autumn-27/artex/config"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	_ "github.com/jackc/pgx/v5/stdlib" // pgx database/sql driver ("pgx")
)

//go:embed schema.sql
var schemaSQL string

// schemaMigrationLockKey is registered in db/locks.go.

// maxOpenConns 是连接池上限，见 Open 里的说明。取值远低于 PostgreSQL 默认的
// max_connections=100，同时远高于应用自身的嵌套取连接深度（启动期的 schema
// advisory lock 会在持有一条连接的同时让 seedBuiltins 另取连接），不会自锁。
const maxOpenConns = 32

var schemaDeadlockRetryDelays = [...]time.Duration{
	100 * time.Millisecond,
	250 * time.Millisecond,
	500 * time.Millisecond,
	time.Second,
}

type schemaExecer interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func isPostgresDeadlock(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "40P01"
}

func applySchemaWithRetry(ctx context.Context, execer schemaExecer, sleep func(time.Duration)) error {
	for attempt := 0; ; attempt++ {
		if _, err := execer.ExecContext(ctx, schemaSQL); err != nil {
			if !isPostgresDeadlock(err) || attempt >= len(schemaDeadlockRetryDelays) {
				return err
			}
			sleep(schemaDeadlockRetryDelays[attempt])
			continue
		}
		return nil
	}
}

// withSchemaMigrationLock pins the session-level lock to one checked-out
// connection. Running pg_advisory_lock through *sql.DB is incorrect because a
// later schema or unlock call may use a different pooled PostgreSQL session.
func withSchemaMigrationLock(ctx context.Context, sqlDB *sql.DB, action func(*sql.Conn) error) (err error) {
	conn, err := sqlDB.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `SELECT pg_advisory_lock($1)`, schemaMigrationLockKey); err != nil {
		return fmt.Errorf("advisory lock: %w", err)
	}
	defer func() {
		if _, unlockErr := conn.ExecContext(context.Background(), `SELECT pg_advisory_unlock($1)`, schemaMigrationLockKey); unlockErr != nil && err == nil {
			err = fmt.Errorf("advisory unlock: %w", unlockErr)
		}
	}()
	return action(conn)
}

// coordinateWithSchemaMigration makes long, multi-table archive transactions
// mutually exclusive with startup DDL while allowing ordinary runtime queries
// to continue normally.
func coordinateWithSchemaMigration(tx *sql.Tx) error {
	if _, err := tx.Exec(`SELECT pg_advisory_xact_lock($1)`, schemaMigrationLockKey); err != nil {
		return fmt.Errorf("coordinate with schema migration: %w", err)
	}
	return nil
}

// coordinateWithSchemaMigrationShared allows read-only archive snapshots to run
// concurrently while remaining mutually exclusive with startup DDL.
func coordinateWithSchemaMigrationShared(tx *sql.Tx) error {
	if _, err := tx.Exec(`SELECT pg_advisory_xact_lock_shared($1)`, schemaMigrationLockKey); err != nil {
		return fmt.Errorf("coordinate with schema migration (shared): %w", err)
	}
	return nil
}

// DSN resolves the PostgreSQL connection string and reports where it came from.
// Precedence: env ARTEX_PG_DSN > config file (config.json). There is no
// built-in default — it errors if neither source is configured.
func DSN() (dsn, source string, err error) {
	return config.PostgresDSN()
}

// DB wraps the shared *sql.DB. PG handles its own connection pool + concurrency
// (MVCC), so unlike the old SQLite store there is no process-wide write mutex.
type DB struct {
	*sql.DB
	agentMu    sync.RWMutex
	agentCache map[string]*Agent
}

// ensureDatabase connects to the postgres system database and creates the target
// database if it does not exist. dsn must be a postgres:// URL.
//
// Automatic creation is optional: a target database that already exists is
// usable whether or not this succeeds, so a deadline on the maintenance route
// is returned as a diagnostic rather than as a fatal startup error. The caller
// continues to the target either way, and surfaces the diagnostic only if the
// target ping also fails.
func ensureDatabase(dsn string) error {
	u, err := url.Parse(dsn)
	if err != nil {
		return nil // unparseable DSN — let the normal Open fail with a clear error
	}
	dbName := strings.TrimPrefix(u.Path, "/")
	if dbName == "" || dbName == "postgres" {
		return nil
	}
	// connect to the postgres maintenance database instead
	adminDSN := *u
	adminDSN.Path = "/postgres"
	admin, err := sql.Open("pgx", adminDSN.String())
	if err != nil {
		return nil // best-effort; let Open surface the real error
	}
	defer admin.Close()
	if pingErr := admin.Ping(); pingErr != nil {
		return maintenanceCreateFailure(dbName, pingErr)
	}
	var exists bool
	_ = admin.QueryRow(`SELECT true FROM pg_database WHERE datname=$1`, dbName).Scan(&exists)
	if !exists {
		if strings.ContainsRune(dbName, 0) {
			return fmt.Errorf("create database %q: invalid database name", dbName)
		}
		if _, err := admin.Exec(`CREATE DATABASE ` + pgx.Identifier{dbName}.Sanitize()); err != nil {
			return fmt.Errorf("create database %q: %w", dbName, err)
		}
	}
	return nil
}

// maintenanceCreateFailure describes a failed maintenance ping. Creation is
// best-effort, so an ordinary failure is reported only through Open's own
// error; when the ping hit the startup deadline, the target database was never
// created, and the caller keeps this diagnostic so a missing database is not
// mistaken for a provisioning fault.
func maintenanceCreateFailure(dbName string, pingErr error) error {
	if errors.Is(pingErr, context.DeadlineExceeded) {
		return fmt.Errorf("connect to the postgres maintenance database to create %q: %w", dbName, pingErr)
	}
	return nil
}

// DefaultStartupConnectTimeout bounds each connection attempt made while
// starting, so an unreachable database is reported as an error instead of
// leaving the process waiting on a TCP connect that never completes.
const DefaultStartupConnectTimeout = 15 * time.Second

// startupConnectTimeoutEnv overrides DefaultStartupConnectTimeout. A Go
// duration ("30s", "2m") or a number of seconds is accepted; an invalid,
// non-positive, or over-maxStartupConnectTimeout value keeps the default.
const startupConnectTimeoutEnv = "ARTEX_PG_CONNECT_TIMEOUT"

// maxStartupConnectTimeout caps the configured bound, keeping every accepted
// value far from int64 nanosecond overflow of time.Duration.
const maxStartupConnectTimeout = 24 * time.Hour

// StartupConnectTimeout returns the bound applied to each connection attempt
// made while starting. The result is always in (0, maxStartupConnectTimeout].
func StartupConnectTimeout() time.Duration {
	raw := strings.TrimSpace(os.Getenv(startupConnectTimeoutEnv))
	if raw == "" {
		return DefaultStartupConnectTimeout
	}
	if d, err := time.ParseDuration(raw); err == nil {
		if d <= 0 || d > maxStartupConnectTimeout {
			return DefaultStartupConnectTimeout
		}
		return d
	}
	if secs, err := strconv.ParseInt(raw, 10, 64); err == nil {
		// Check before multiplying: secs*int64(time.Second) wraps silently.
		if secs <= 0 || secs > int64(maxStartupConnectTimeout/time.Second) {
			return DefaultStartupConnectTimeout
		}
		return time.Duration(secs) * time.Second
	}
	return DefaultStartupConnectTimeout
}

// connectTimeoutSeconds renders timeout as the driver's whole-second
// connect_timeout, rounding up so sub-second bounds never become 0 ("no timeout").
func connectTimeoutSeconds(timeout time.Duration) int64 {
	if timeout <= 0 {
		return 0
	}
	secs := int64(timeout / time.Second)
	if timeout%time.Second != 0 {
		if secs == math.MaxInt64/int64(time.Second) {
			return 0
		}
		secs++
	}
	return secs
}

// hasConnectTimeout reports whether a URL query already names connect_timeout.
func hasConnectTimeout(rawQuery string) bool {
	for rawQuery != "" {
		var pair string
		pair, rawQuery, _ = strings.Cut(rawQuery, "&")
		key, _, _ := strings.Cut(pair, "=")
		if k, err := url.QueryUnescape(key); err == nil {
			key = k
		}
		if strings.Trim(key, " ") == "connect_timeout" {
			return true
		}
	}
	return false
}

// pgxQueryStart returns the offset of the '?' that starts the URL query, or -1,
// mirroring pgconn's parseURLSettings ('#' is data, not a fragment; '?' and '#'
// are literal inside userinfo; host lists are comma separated).
func pgxQueryStart(dsn string) int {
	p := dsn
	for _, prefix := range []string{"postgres://", "postgresql://"} {
		if strings.HasPrefix(p, prefix) {
			p = p[len(prefix):]
			break
		}
	}
	if i := strings.IndexAny(p, "@/"); i >= 0 && p[i] == '@' {
		p = p[i+1:]
	}
	for {
		if strings.HasPrefix(p, "[") {
			end := strings.IndexByte(p, ']')
			if end < 0 {
				return -1
			}
			p = p[end+1:]
			if strings.HasPrefix(p, ":") {
				p = p[1:]
				i := strings.IndexAny(p, "/?,")
				if i < 0 {
					return -1
				}
				p = p[i:]
			}
		} else {
			i := strings.IndexAny(p, ":/?,")
			if i < 0 {
				return -1
			}
			p = p[i:]
			if strings.HasPrefix(p, ":") {
				p = p[1:]
				j := strings.IndexAny(p, "/?,")
				if j < 0 {
					return -1
				}
				p = p[j:]
			}
		}
		if strings.HasPrefix(p, ",") {
			p = p[1:]
			continue
		}
		break
	}
	if strings.HasPrefix(p, "/") {
		p = p[1:]
	}
	if i := strings.IndexByte(p, '?'); i >= 0 {
		return len(dsn) - len(p) + i
	}
	return -1
}

// withConnectTimeout adds connect_timeout to a postgres:// URL or keyword/value
// DSN when neither the DSN, PGCONNECT_TIMEOUT, nor a pg_service file already
// configures one. Malformed DSNs are returned unchanged so Open reports them.
func withConnectTimeout(dsn string, timeout time.Duration) string {
	secs := connectTimeoutSeconds(timeout)
	if secs <= 0 {
		return dsn
	}
	isURL := strings.HasPrefix(dsn, "postgres://") || strings.HasPrefix(dsn, "postgresql://")
	if !isURL && dsn == "" {
		return dsn
	}
	param := "connect_timeout=" + strconv.FormatInt(secs, 10)
	if !isURL {
		if kvNamesConnectTimeout(dsn) || envNamesConnectTimeout() {
			return dsn
		}
		if cfg, err := pgx.ParseConfig(dsn); err != nil || cfg.ConnectTimeout != 0 {
			return dsn
		}
		return param + " " + dsn
	}
	if envNamesConnectTimeout() {
		return dsn
	}
	at := pgxQueryStart(dsn)
	rawQuery := ""
	if at >= 0 {
		rawQuery = dsn[at+1:]
	}
	if hasConnectTimeout(rawQuery) {
		return dsn
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil || cfg.ConnectTimeout != 0 {
		return dsn
	}
	if at < 0 {
		return dsn + "?" + param
	}
	if rawQuery == "" || strings.HasSuffix(rawQuery, "&") {
		return dsn + param
	}
	return dsn + "&" + param
}

func envNamesConnectTimeout() bool {
	return os.Getenv("PGCONNECT_TIMEOUT") != ""
}

// kvSpace is the whitespace pgconn's keyword/value parser treats as a
// separator or as trivia.
const kvSpace = " \t\n\r\v\f"

// kvNamesConnectTimeout reports whether a keyword/value DSN carries a
// connect_timeout key in any position (including an explicit 0).
func kvNamesConnectTimeout(dsn string) bool {
	named := false
	s := dsn
	for len(s) > 0 {
		s = strings.TrimLeft(s, kvSpace)
		eq := strings.IndexByte(s, '=')
		if eq < 0 {
			break
		}
		key := strings.Trim(s[:eq], kvSpace)
		s = strings.TrimLeft(s[eq+1:], kvSpace)
		switch {
		case strings.HasPrefix(s, "'"):
			i := 1
			for ; i < len(s); i++ {
				if s[i] == '\\' {
					i++
					continue
				}
				if s[i] == '\'' {
					break
				}
			}
			if i >= len(s) {
				return false
			}
			s = s[i+1:]
		default:
			i := 0
			for ; i < len(s); i++ {
				if strings.IndexByte(kvSpace, s[i]) >= 0 {
					break
				}
				if s[i] == '\\' {
					i++
					if i == len(s) {
						break
					}
				}
			}
			if i > len(s) {
				i = len(s)
			}
			s = s[i:]
		}
		if key == "connect_timeout" {
			named = true
		}
	}
	if !named {
		return false
	}
	_, err := pgx.ParseConfig(dsn)
	return err == nil
}

// connectionError keeps driver diagnostics out of user-facing logs while
// preserving errors.Is and errors.As for cancellation and retry decisions.
type connectionError struct {
	operation       string
	cause           error
	provisioningErr error
}

func (e *connectionError) Error() string {
	detail := "connection failed"
	var parseErr *pgconn.ParseConfigError
	var networkErr net.Error
	var postgresErr *pgconn.PgError
	switch {
	case errors.As(e.cause, &parseErr):
		detail = "invalid connection configuration"
	case errors.Is(e.cause, context.Canceled):
		detail = "connection canceled"
	case errors.Is(e.cause, context.DeadlineExceeded):
		detail = "connection deadline exceeded"
	case errors.As(e.cause, &postgresErr):
		switch postgresErr.Code {
		case "28P01", "28000":
			detail = "authentication failed"
		case "3D000":
			detail = "database does not exist"
		case "53300":
			detail = "connection limit reached"
		default:
			detail = "database rejected connection"
		}
	case errors.As(e.cause, &networkErr):
		if networkErr.Timeout() {
			detail = "network connection timed out"
		} else {
			detail = "network connection failed"
		}
	}
	msg := e.operation + ": " + detail
	if e.provisioningErr != nil {
		prov := (&connectionError{operation: "maintenance database", cause: e.provisioningErr}).Error()
		msg += " (automatic database creation did not complete: " + prov + ")"
	}
	return msg
}
func (e *connectionError) Unwrap() error { return e.cause }

// Open connects, applies the schema (idempotent), and seeds builtin rows.
func Open(dsn string) (*DB, error) {
	startupDSN := withConnectTimeout(dsn, StartupConnectTimeout())
	provisioningErr := ensureDatabase(startupDSN)
	if provisioningErr != nil && !errors.Is(provisioningErr, context.DeadlineExceeded) {
		return nil, &connectionError{operation: "prepare postgres", cause: provisioningErr}
	}
	sqlDB, err := sql.Open("pgx", startupDSN)
	if err != nil {
		return nil, &connectionError{operation: "open postgres", cause: err}
	}
	// database/sql 默认不限制连接数：池里没有空闲连接时会无条件新建，一路顶到
	// PostgreSQL 的 max_connections（默认 100）才被拒，于是高峰期的查询拿到的是
	// `FATAL: sorry, too many clients already` 这种**错误**。封顶之后超额查询改为
	// 排队等待空闲连接——同样的负载下变成变慢而不是报错，调用方不必再去区分
	// "读不到"和"没有"。maxOpenConns 要留出余量给 psql / reset-password.sh 以及
	// 可能并存的其他实例；若 max_connections 调低过，这里也要跟着往下调。
	sqlDB.SetMaxOpenConns(maxOpenConns)
	sqlDB.SetMaxIdleConns(maxOpenConns)
	sqlDB.SetConnMaxLifetime(30 * time.Minute)
	sqlDB.SetConnMaxIdleTime(5 * time.Minute)
	if err := sqlDB.Ping(); err != nil {
		sqlDB.Close()
		return nil, &connectionError{operation: "ping postgres", cause: err, provisioningErr: provisioningErr}
	}
	d := &DB{DB: sqlDB}
	// pgx runs multi-statement Exec via the simple protocol when there are no args.
	// Keep the dedicated lock connection checked out until both DDL and seeding
	// finish so concurrent application instances cannot initialize out of order.
	err = withSchemaMigrationLock(context.Background(), sqlDB, func(conn *sql.Conn) error {
		if err := applySchemaWithRetry(context.Background(), conn, time.Sleep); err != nil {
			return fmt.Errorf("apply schema: %w", err)
		}
		if err := d.seedBuiltins(); err != nil {
			return fmt.Errorf("seed builtins: %w", err)
		}
		return nil
	})
	if err != nil {
		sqlDB.Close()
		return nil, err
	}
	return d, nil
}

// builtinAgent describes one of the fixed agents and its prompt-variable catalog.
type builtinAgent struct {
	key, name, role, desc string
	vars                  []promptVar
	interactiveShell      bool // 建行时的默认交互式 shell 开关；ON CONFLICT 不覆盖用户后续手动开关
	runSeconds            *int // 建行时的单次 run 墙钟上限(秒)；nil=用种子默认(1200)，0=不限时
}

type promptVar struct{ name, desc, example, source string }

// intp 返回 v 的指针，用于给 builtinAgent 可选字段(如 runSeconds)显式取值。
func intp(v int) *int { return &v }

// builtinAgents mirrors docs §5(a). 内置工具不入库；这里只 seed agent + 变量目录。
// 注：planner/worker/mainagent/auto 的交互式 shell 默认由下方 interactive_shell_default_v1
// 块统一置 true（尊重后续 toggle）；这里的 interactiveShell 只给需要「建行即默认开」的新 agent。
var builtinAgents = []builtinAgent{
	{"goals", "目标拆解", "goals", "把渗透任务目标拆解成若干独立、可验证的子目标。", []promptVar{
		{"EngagementDescription", "任务描述（测试对象/背景）", "测试 example.com 站点", "exploration"},
		// Now 是全局 runtime 变量(见 server.globalPromptVars),不再在各 agent 目录里
		// 重复定义,否则 withGlobalVars 追加时会与全局项撞名。
	}, false, nil},
	{"planner", "规划", "planner", "读取态势、判定目标，只在确有未覆盖的新方向时补充探索意图（每任务一个规划循环）。", []promptVar{
		{"Goal", "任务总目标", "拿下 example.com 的管理员权限", "exploration"},
		{"AssetSummary", "资产计数/类型分布摘要(可选)", "domain:3 ip:5 site:2", "distilled"},
	}, false, nil},
	{"mainagent", "主", "main", "人机接口：观察进展，把人的意图落成 hint 或高优先级意图。", []promptVar{
		{"Goal", "当前任务目标", "拿下 example.com 的管理员权限", "exploration"},
		{"AssetSummary", "开局态势摘要(可选)", "domain:3 ip:5", "distilled"},
		{"FindingsSummary", "已确认漏洞摘要(可选)", "high:1 medium:2", "distilled"},
	}, false, nil},
	{"worker", "执行", "worker", "领取一条意图执行，把发现的事实/漏洞写回知识图谱后停止。", []promptVar{
		{"ProxyAddr", "记录代理地址(驱动 if 双文案)", "127.0.0.1:8080", "runtime"},
		{"WorkerName", "worker 自我标识(可选)", "worker-1", "runtime"},
	}, false, nil},
	// Auto:内置「平台操作」agent。不参与渗透编排循环,经对话页驱动,用工具操作平台。
	{"auto", "Auto", "assistant", "平台操作助手：用工具管理任务(建/看/暂停/给提示)与资产，并可创建/修改 skill、自定义工具、MCP。", nil, false, nil},
	// 渗透测试:内置「独立渗透」agent。经对话页驱动,一人从侦察到收尾走完整条渗透链,自己规划自己执行自己验证。默认开启交互式 shell。
	{"pentest", "渗透测试", "assistant", "独立渗透 agent：一人从侦察→找攻击面→深入利用→验证→收尾走完整条链，自己规划、自己执行、自己对抗式验证。", nil, true, intp(0)},
}

// seedBuiltins inserts the fixed built-in agents and their variable catalog (idempotent).
func (d *DB) seedBuiltins() error {
	for _, a := range builtinAgents {
		var agentID int64
		err := d.QueryRow(`
INSERT INTO agents(key, name, description, role, builtin, enabled, interactive_shell, run_seconds)
VALUES ($1, $2, NULLIF($3,''), $4, true, true, $5, COALESCE($6, 1200))
ON CONFLICT (key) DO UPDATE SET name = EXCLUDED.name, description = EXCLUDED.description
RETURNING id`, a.key, a.name, a.desc, a.role, a.interactiveShell, a.runSeconds).Scan(&agentID)
		if err != nil {
			return fmt.Errorf("agent %s: %w", a.key, err)
		}
		for _, v := range a.vars {
			if _, err := d.Exec(`
INSERT INTO agent_prompt_vars(agent_id, var_name, description, example, source)
VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (agent_id, var_name) DO UPDATE
  SET description = EXCLUDED.description, example = EXCLUDED.example, source = EXCLUDED.source`,
				agentID, v.name, v.desc, v.example, v.source); err != nil {
				return fmt.Errorf("agent %s var %s: %w", a.key, v.name, err)
			}
		}
	}
	// Drop catalog entries for variables that were renamed, so the white-list no
	// longer advertises a name templates can't resolve (EngagementTitle→Description).
	// 'Now' 从各 agent 目录提升为全局 runtime 变量后,旧库里 goals 仍残留一条 'Now'
	// 会与全局项撞名(前端变量列表 key 重复);一并清掉。
	if _, err := d.Exec(`DELETE FROM agent_prompt_vars WHERE var_name IN ('EngagementTitle', 'CoverageGaps', 'Now')`); err != nil {
		return fmt.Errorf("cleanup renamed vars: %w", err)
	}
	// Default-on interactive_shell for the runtime agents (planner/worker/mainagent/auto)
	// ONCE — respects a later user toggle-off (guarded by a settings flag). goals(one-shot
	// decomposer) stays off. Runs after the column exists (schema applied before seed).
	if v, _, _ := d.GetSetting("interactive_shell_default_v1"); v != "true" {
		if _, err := d.Exec(`UPDATE agents SET interactive_shell=true WHERE key IN ('planner','worker','mainagent','auto')`); err != nil {
			return fmt.Errorf("seed interactive_shell defaults: %w", err)
		}
		_ = d.SetSetting("interactive_shell_default_v1", "true")
	}
	// Seed the built-in browser (Playwright) MCP once — DISABLED by default (用户
	// 需要时自行启用), no proxy by default. The traffic-capture toggle injects/strips
	// the recording proxy + CA at runtime (server.Manager.syncBrowserMCPProxy).
	// Insert only if absent so we never clobber user edits (args/env/enabled/
	// visibility) on restart.
	if _, err := d.Exec(`
INSERT INTO mcp_servers(name, transport, command, args, env, enabled)
VALUES ('browser', 'stdio', 'npx', $1, '{}', false)
ON CONFLICT (name) DO NOTHING`,
		`["@playwright/mcp","--headless"]`); err != nil {
		return fmt.Errorf("seed browser mcp: %w", err)
	}
	// NOTE: the placeholder ScopeSentry data-source MCP (empty URL + empty X-API-Key,
	// disabled) is seeded directly in schema.sql §F so a raw `psql < schema.sql` init
	// also gets it. schema.sql is Exec'd on every startup, so it stays idempotent.
	if err := d.seedBuiltinSkillVisibility(); err != nil {
		return fmt.Errorf("seed skill visibility: %w", err)
	}
	if err := d.seedDefaultInterceptRules(); err != nil {
		return fmt.Errorf("seed intercept rules: %w", err)
	}
	if err := d.seedDefaultInterceptRulesV2(); err != nil {
		return fmt.Errorf("seed intercept rules v2: %w", err)
	}
	if err := d.seedDefaultInterceptRulesV3(); err != nil {
		return fmt.Errorf("seed intercept rules v3: %w", err)
	}
	if err := d.seedDefaultInterceptRulesV4(); err != nil {
		return fmt.Errorf("seed intercept rules v4: %w", err)
	}
	if err := d.seedDefaultInterceptRulesV5(); err != nil {
		return fmt.Errorf("seed intercept rules v5: %w", err)
	}
	if err := d.seedDefaultInterceptRulesV6(); err != nil {
		return fmt.Errorf("seed intercept rules v6: %w", err)
	}
	if err := d.seedDefaultAssetInterceptRules(); err != nil {
		return fmt.Errorf("seed asset intercept rules: %w", err)
	}
	return nil
}

// seedDefaultAssetInterceptRules inserts the built-in asset blocklist (fuzzy
// domain matches for government / education sites) once on first startup. Gated
// by a settings flag so a user's later disable/delete is never resurrected on
// restart — same policy as the intercept-rule seed.
func (d *DB) seedDefaultAssetInterceptRules() error {
	if v, _, _ := d.GetSetting("asset_intercept_default_rules_v1"); v == "done" {
		return nil
	}
	rules := []struct {
		kind    string
		pattern string
		note    string
	}{
		{"fuzzy_domain", ".gov", "[内置] 政府网站 (.gov)"},
		{"fuzzy_domain", ".gov.cn", "[内置] 政府网站 (.gov.cn)"},
		{"fuzzy_domain", ".edu", "[内置] 教育网站 (.edu)"},
		{"fuzzy_domain", ".edu.cn", "[内置] 教育网站 (.edu.cn)"},
	}
	for _, r := range rules {
		if _, err := d.Exec(`
INSERT INTO asset_intercept_rules(enabled, kind, pattern, note, builtin)
VALUES (true, $1, $2, $3, true)
ON CONFLICT DO NOTHING`, r.kind, r.pattern, r.note); err != nil {
			return fmt.Errorf("asset rule %q: %w", r.pattern, err)
		}
	}
	return d.SetSetting("asset_intercept_default_rules_v1", "done")
}

// builtinSkillVisibility maps a shipped skill's directory name → the built-in
// agent keys that should see it by default. The skill FILES themselves live on the
// filesystem (SkillDir, loaded by norma at runtime); DB only carries this visibility
// binding. Skills omitted here (e.g. playwright-cli, scopesentry) ship invisible by
// default — the user turns them on per-agent when needed. scopesentry additionally
// declares `mcps: ScopeSentry`, which only takes effect once it's made visible and
// that MCP is enabled/configured.
var builtinSkillVisibility = map[string][]string{
	"api-recon": {"auto", "pentest", "worker"},
}

// seedBuiltinSkillVisibility binds the shipped built-in skills to their default
// agents. Insert-if-absent (ON CONFLICT DO NOTHING) so a user's later toggle-off is
// never resurrected on restart — matches the browser-MCP / intercept-rule seed policy.
func (d *DB) seedBuiltinSkillVisibility() error {
	for skillName, agentKeys := range builtinSkillVisibility {
		for _, key := range agentKeys {
			if _, err := d.Exec(`
INSERT INTO agent_skill_visibility(agent_id, skill_name, enabled)
SELECT id, $2, true FROM agents WHERE key=$1
ON CONFLICT (agent_id, skill_name) DO NOTHING`, key, skillName); err != nil {
				return fmt.Errorf("skill %s → agent %s: %w", skillName, key, err)
			}
		}
	}
	return nil
}

const (
	legacyRecursiveForceDeletePattern      = `(?i)\brm\b.{0,80}(?:-[a-z]*r[a-z]*f[a-z]*|-[a-z]*f[a-z]*r[a-z]*|--recursive|--no-preserve-root)`
	recursiveForceDeletePattern            = `(?i)(?:^|[\s;|&("'])(?:/[^\s"']*/)?rm\b.{0,120}(?:-[a-z]*r[a-z]*f[a-z]*|-[a-z]*f[a-z]*r[a-z]*|(?:-[a-z]*r\b|--recursive\b).{0,80}(?:-[a-z]*f\b|--force\b)|(?:-[a-z]*f\b|--force\b).{0,80}(?:-[a-z]*r\b|--recursive\b)|--recursive\b|--no-preserve-root)`
	legacyDestructiveSystemCommandsPattern = `(?i)\b(rm\s+-rf\s+/|mkfs|dd\s+if=|:\(\)\s*\{|shutdown|reboot|>\s*/dev/sd)`
	v4DestructiveSystemCommandsPattern     = `(?i)(?:(?:/[^\s"']*/)?rm\b.{0,80}(?:-[a-z]*r[a-z]*f[a-z]*|-[a-z]*f[a-z]*r[a-z]*|(?:-[a-z]*r|--recursive).{0,40}(?:-[a-z]*f|--force)|(?:-[a-z]*f|--force).{0,40}(?:-[a-z]*r|--recursive))\s+/|\b(?:mkfs(?:\.[a-z0-9]+)?|wipefs|blkdiscard)\b|\bdd\b.{0,40}\bif=|:\(\)\s*\{|\b(?:shutdown|reboot|halt|poweroff)\b|>\s*/dev/(?:sd|hd|vd|xvd|nvme|mmcblk|disk))`
	destructiveSystemCommandsPattern       = `(?i)(?:(?:/[^\s"']*/)?rm\b.{0,80}(?:-[a-z]*r[a-z]*f[a-z]*|-[a-z]*f[a-z]*r[a-z]*|(?:-[a-z]*r|--recursive).{0,40}(?:-[a-z]*f|--force)|(?:-[a-z]*f|--force).{0,40}(?:-[a-z]*r|--recursive))\s+/|\b(?:mkfs(?:\.[a-z0-9]+)?|wipefs|blkdiscard)\b|\bdd\b.{0,40}\bif=|:\(\)\s*\{|\b(?:shutdown|reboot|halt|poweroff)\b|>[|&]?\s*(?:\\?"|')?/dev/(?:(?:sd[a-z]{1,3}|x?vd[a-z]{1,2}|hd[a-z])\d*\b|nvme\d|mmcblk\d|disk))`

	oldKillAllProcessesPattern = `\bkill\s+-9\s+-1\b|\bkillall\s+-9\b`
	killAllProcessesPattern    = `\bkill\s+(?i:-(?:9|KILL|SIGKILL)|-[sn]\s+(?:9|KILL|SIGKILL)|--signal[=\s]+(?:9|KILL|SIGKILL))\s+(?:--\s+)?-1\b|\bkillall\s+-9\b`

	oldFlushFirewallPattern = `\biptables\s+(?:-F|--flush)\b|\bnft\s+flush\s+ruleset\b`
	flushFirewallPattern    = `\biptables(?:\s+-[^\s|&;"\\]*(?:\s+[^-\s|&;"\\][^\s|&;"\\]*)?){0,8}?\s+(?:-F|--flush)\b|\bnft\s+flush\s+ruleset\b`

	oldCurlDeletePattern = `(?i)\bcurl\b[^|\n&;"]{0,300}(?:-X\s*DELETE|--request\s+DELETE|-XDELETE)|\bwget\b[^|\n&;"]{0,300}--method[=\s]+DELETE`
	curlDeletePattern    = `(?i)\bcurl\b[^|\n&;"]{0,300}(?:(?-i:-[0-46BGIJLMNORSVZafgijklnpqsv#]*X)\s*DELETE\b|--request[=\s]+DELETE)|\bwget\b[^|\n&;"]{0,300}--method[=\s]+DELETE`

	oldPythonHTTPDeletePattern = `(?i)\b(?:requests|httpx|aiohttp|urllib\.request)\.delete\s*\(|session\.delete\s*\(|client\.delete\s*\(`
	pythonHTTPDeletePattern    = `(?i)\b(?:requests|httpx|aiohttp|urllib\.request)\.delete\s*\(|session\.delete\s*\(|client\.delete\s*\(|\brequest\s*\((?:\s|\\[nrt])*\\?['"]DELETE\\?['"]`

	oldJSDeleteMethodPattern = `(?i)axios\.delete\s*\(|method\s*[:=]\s*['"]DELETE['"]`
	jsDeleteMethodPattern    = `(?i)axios\.delete\s*\(|method\\?['"]?\s*[:=]\s*\\?['"]DELETE\\?['"]`

	oldDeleteCriticalSystemDirsPattern = `\brm\b[^"'\n]{0,60}["'\s](/|/etc|/bin|/usr|/boot|/var|/lib|/sys|/proc|/dev|/sbin|/root)`
	deleteCriticalSystemDirsPattern    = `\brm\b[^"'\n]{0,60}["'\s](?:/(?:[^A-Za-z0-9_.-]|$)|/(?:etc|bin|usr|boot|var|lib|sys|proc|dev|sbin|root)(?:[^A-Za-z0-9_.-]|$))`
)

// seedDefaultInterceptRules inserts built-in safety intercept rules once on
// first startup. The seed is gated by a settings flag so user edits (disable,
// delete, re-order) are never overwritten on subsequent restarts.
func (d *DB) seedDefaultInterceptRules() error {
	if v, _, _ := d.GetSetting("intercept_default_rules_v1"); v == "done" {
		return nil
	}
	type rule struct {
		name     string
		target   string // tool_name | tool_input
		typ      string // string | regex
		pattern  string
		action   string
		message  string
		priority int
	}
	rules := []rule{
		// ── 系统破坏性命令 (priority 100) ──────────────────────────────────
		{
			name:     "[内置] 递归强制删除 rm -rf",
			target:   "tool_input",
			typ:      "regex",
			pattern:  recursiveForceDeletePattern,
			action:   "deny",
			message:  "禁止执行递归强制删除（rm -rf / rm --recursive），可能永久损坏系统或靶机环境",
			priority: 100,
		},
		{
			name:     "[内置] 删除系统关键目录",
			target:   "tool_input",
			typ:      "regex",
			pattern:  deleteCriticalSystemDirsPattern,
			action:   "deny",
			message:  "禁止删除系统关键路径",
			priority: 100,
		},
		{
			name:     "[内置] 磁盘格式化 mkfs",
			target:   "tool_input",
			typ:      "regex",
			pattern:  `\bmkfs\b`,
			action:   "deny",
			message:  "禁止格式化磁盘（mkfs）",
			priority: 100,
		},
		{
			name:     "[内置] 覆写磁盘设备 dd",
			target:   "tool_input",
			typ:      "regex",
			pattern:  `\bdd\b[^|\n]{0,100}\bof=\s*/dev/[a-zA-Z]`,
			action:   "deny",
			message:  "禁止使用 dd 覆写磁盘设备",
			priority: 100,
		},
		{
			name:     "[内置] Fork 炸弹",
			target:   "tool_input",
			typ:      "regex",
			pattern:  `:\(\)\s*\{[^}]*:\|:`,
			action:   "deny",
			message:  "禁止执行 Fork 炸弹",
			priority: 100,
		},
		{
			name:     "[内置] 关机 / 重启",
			target:   "tool_input",
			typ:      "regex",
			pattern:  `\b(?:shutdown|reboot|halt|poweroff|init\s+[06])\b`,
			action:   "deny",
			message:  "禁止执行关机或重启命令",
			priority: 100,
		},
		{
			name:     "[内置] 杀死全部进程",
			target:   "tool_input",
			typ:      "regex",
			pattern:  killAllProcessesPattern,
			action:   "deny",
			message:  "禁止 kill -9 -1 或 killall -9（杀死所有进程）",
			priority: 100,
		},
		{
			name:     "[内置] 磁盘擦除 shred / wipe",
			target:   "tool_input",
			typ:      "regex",
			pattern:  `\b(?:shred|wipe)\b[^|\n]{0,80}/dev/[a-zA-Z]`,
			action:   "deny",
			message:  "禁止对磁盘设备执行 shred/wipe 擦除",
			priority: 100,
		},
		{
			name:     "[内置] 清空防火墙规则",
			target:   "tool_input",
			typ:      "regex",
			pattern:  flushFirewallPattern,
			action:   "deny",
			message:  "禁止清空防火墙规则（iptables -F / nft flush）",
			priority: 100,
		},
		// ── 数据库破坏性操作 (priority 90) ─────────────────────────────────
		{
			name:     "[内置] SQL DROP DATABASE / TABLE / SCHEMA",
			target:   "tool_input",
			typ:      "regex",
			pattern:  `(?i)\bDROP\s+(?:DATABASE|TABLE|SCHEMA|INDEX|VIEW|TABLESPACE|USER|ROLE)\b`,
			action:   "deny",
			message:  "禁止执行 DROP 操作，可能不可逆地销毁数据库对象",
			priority: 90,
		},
		{
			name:     "[内置] SQL TRUNCATE",
			target:   "tool_input",
			typ:      "regex",
			pattern:  `(?i)\bTRUNCATE\s+(?:TABLE\s+)?\w`,
			action:   "deny",
			message:  "禁止执行 TRUNCATE，可能清空数据表所有数据",
			priority: 90,
		},
		{
			name:     "[内置] MongoDB drop / dropDatabase",
			target:   "tool_input",
			typ:      "regex",
			pattern:  `(?i)\.(?:dropDatabase|dropCollection|drop)\s*\(`,
			action:   "deny",
			message:  "禁止执行 MongoDB drop 操作",
			priority: 90,
		},
		{
			name:     "[内置] Redis FLUSHALL / FLUSHDB",
			target:   "tool_input",
			typ:      "regex",
			pattern:  `(?i)\b(?:FLUSHALL|FLUSHDB)\b`,
			action:   "deny",
			message:  "禁止执行 Redis FLUSHALL / FLUSHDB，可能清空全部缓存数据",
			priority: 90,
		},
		// ── HTTP 破坏性请求 (priority 80) ──────────────────────────────────
		// Agent 发送 DELETE 请求的三种常见方式：
		//   1. curl -X DELETE / --request DELETE（Bash 工具直接执行或写入脚本）
		//   2. Python HTTP 客户端 .delete() 方法
		//   3. JS/通用脚本里的 method: 'DELETE' / method="DELETE"
		{
			name:     "[内置] curl / wget 发送 DELETE 请求",
			target:   "tool_input",
			typ:      "regex",
			pattern:  curlDeletePattern,
			action:   "deny",
			message:  "禁止通过 curl/wget 发送 HTTP DELETE 请求，可能删除目标系统数据",
			priority: 80,
		},
		{
			name:     "[内置] Python HTTP 客户端 DELETE（requests/httpx/aiohttp）",
			target:   "tool_input",
			typ:      "regex",
			pattern:  pythonHTTPDeletePattern,
			action:   "deny",
			message:  "禁止使用 Python HTTP 客户端发送 DELETE 请求",
			priority: 80,
		},
		{
			name:     "[内置] 脚本中声明 HTTP DELETE 方法（JS/通用）",
			target:   "tool_input",
			typ:      "regex",
			pattern:  jsDeleteMethodPattern,
			action:   "deny",
			message:  "禁止在脚本中声明并发送 HTTP DELETE 请求",
			priority: 80,
		},
		{
			name:     "[内置] 批量清空 / 清除接口路径",
			target:   "tool_input",
			typ:      "regex",
			pattern:  `(?i)/(?:clear|wipe|flush|purge|truncate|drop|destroy|factory[-_]reset|reset[-_]all)(?:[/?#"'\s]|$)`,
			action:   "deny",
			message:  "禁止调用批量清空或销毁类接口（/clear /wipe /flush /purge 等）",
			priority: 80,
		},
	}
	for _, r := range rules {
		if _, err := d.Exec(`
INSERT INTO intercept_rules(name, enabled, priority, match_target, match_type, pattern, action, message, timeout_enabled, timeout_seconds, timeout_action)
VALUES ($1, true, $2, $3, $4, $5, $6, $7, false, 60, 'deny')
ON CONFLICT DO NOTHING`,
			r.name, r.priority, r.target, r.typ, r.pattern, r.action, r.message,
		); err != nil {
			return fmt.Errorf("rule %q: %w", r.name, err)
		}
	}
	return d.SetSetting("intercept_default_rules_v1", "done")
}

// seedDefaultInterceptRulesV2 migrates the two safety patterns that used to be
// hard-coded in guard.go (destructive shell + data-exfil pipe) into ordinary
// intercept rules. Gated by its own flag so it also lands on DBs that already ran
// v1. Unlike the old guard.go floor, these are plain [内置] rules — the user can
// disable or delete them. The exfil rule ships DISABLED by default (its
// curl/wget/nc pipe pattern mis-fires on legitimate CTF/pentest reverse-shell and
// data-transfer pipes); enable it manually when exfil gating is actually wanted.
func (d *DB) seedDefaultInterceptRulesV2() error {
	if v, _, _ := d.GetSetting("intercept_default_rules_v2"); v == "done" {
		return nil
	}
	rules := []struct {
		name     string
		pattern  string
		action   string
		message  string
		enabled  bool
		priority int
	}{
		{
			name:     "[内置] 破坏性系统命令",
			pattern:  destructiveSystemCommandsPattern,
			action:   "deny",
			message:  "破坏性命令被拒绝（rm -rf / / mkfs / dd / fork bomb / 关机重启 / 覆写磁盘设备）",
			enabled:  true,
			priority: 100,
		},
		{
			name:     "[内置] 数据外泄管道",
			pattern:  `(?i)(curl|wget|nc|ncat)\b[^|]*\b(\|\s*(curl|wget|nc))`,
			action:   "deny",
			message:  "疑似数据外泄管道被拒绝（命令输出经 curl/wget/nc 外传）",
			enabled:  false,
			priority: 80,
		},
	}
	for _, r := range rules {
		if _, err := d.Exec(`
INSERT INTO intercept_rules(name, enabled, priority, match_target, match_type, pattern, action, message, timeout_enabled, timeout_seconds, timeout_action)
VALUES ($1, $2, $3, 'tool_input', 'regex', $4, $5, $6, false, 60, 'deny')
ON CONFLICT DO NOTHING`,
			r.name, r.enabled, r.priority, r.pattern, r.action, r.message,
		); err != nil {
			return fmt.Errorf("rule %q: %w", r.name, err)
		}
	}
	return d.SetSetting("intercept_default_rules_v2", "done")
}

// seedDefaultInterceptRulesV3 adds the delete-endpoint path rule. The v1 HTTP rules
// only catch the DELETE *method* (curl -X DELETE, requests.delete(, method:'DELETE'),
// and v1's path rule covers only /clear /wipe /flush /purge /truncate /drop /destroy
// /factory-reset /reset-all — so a plain `curl 'http://t/api/user/delete?id=1'` (a
// delete endpoint reached with GET/POST, which is how most web apps expose deletion)
// slipped through every built-in rule. Own flag so it also lands on DBs that already
// ran v1/v2, where editing the v1 seed would have no effect.
//
// The pattern deliberately requires a separator after the verb so /delivery,
// /details, /delta and /delegate do not match, while /deleteAll, /delete_user and
// /delete-user do. destroy is re-covered here because v1's rule does not allow a
// suffix (/destroyAll was missed).
//
// Exported as a package const only so the seeded regex is unit-testable without a DB.
const deleteEndpointPathPattern = `(?i)/(?:(?:delete|remove|unlink|erase|destroy)[-\w]*|del)(?:[/?#"'\s]|$)`

func (d *DB) seedDefaultInterceptRulesV3() error {
	if v, _, _ := d.GetSetting("intercept_default_rules_v3"); v == "done" {
		return nil
	}
	const name = "[内置] 删除类接口路径"
	if _, err := d.Exec(`
INSERT INTO intercept_rules(name, enabled, priority, match_target, match_type, pattern, action, message, timeout_enabled, timeout_seconds, timeout_action)
SELECT $1, true, 80, 'tool_input', 'regex', $2, 'deny', $3, false, 60, 'deny'
WHERE NOT EXISTS (SELECT 1 FROM intercept_rules WHERE name = $1)`,
		name,
		deleteEndpointPathPattern,
		"禁止调用删除类接口（/delete /remove /unlink /erase 等），不论使用哪种 HTTP 方法——多数应用的删除接口用 GET/POST 就能触发，同样会真实删除目标数据",
	); err != nil {
		return fmt.Errorf("rule %q: %w", name, err)
	}
	return d.SetSetting("intercept_default_rules_v3", "done")
}

// seedDefaultInterceptRulesV4 upgrades untouched built-in destructive command
// rules to catch flag-splitting, absolute rm paths, nvme/vd devices, and fork
// bombs inside JSON without overwriting operator-customized patterns.
func (d *DB) seedDefaultInterceptRulesV4() error {
	if v, _, _ := d.GetSetting("intercept_default_rules_v4"); v == "done" {
		return nil
	}
	upgrades := []struct {
		name       string
		oldPattern string
		newPattern string
	}{
		{"[内置] 递归强制删除 rm -rf", legacyRecursiveForceDeletePattern, recursiveForceDeletePattern},
		{"[内置] 破坏性系统命令", legacyDestructiveSystemCommandsPattern, destructiveSystemCommandsPattern},
	}
	for _, u := range upgrades {
		if _, err := d.Exec(
			`UPDATE intercept_rules SET pattern = $1 WHERE name = $2 AND pattern = $3`,
			u.newPattern, u.name, u.oldPattern,
		); err != nil {
			return err
		}
	}
	return d.SetSetting("intercept_default_rules_v4", "done")
}

// seedDefaultInterceptRulesV5 widens six built-in deny rules in place to catch
// equivalent command spellings (curl --request=DELETE / -sX DELETE without
// catching -x proxy, kill -KILL / --signal=KILL -1, iptables options before
// -F/--flush, quoted/append disk redirects, Python .request("DELETE", ...), and
// JSON-escaped method="DELETE"). Only untouched rows matching the old seed text
// are updated; operator edits, disabled flags, and deletions are preserved.
func (d *DB) seedDefaultInterceptRulesV5() error {
	if v, _, _ := d.GetSetting("intercept_default_rules_v5"); v == "done" {
		return nil
	}
	upgrades := []struct {
		name       string
		oldPattern string
		newPattern string
	}{
		{"[内置] curl / wget 发送 DELETE 请求", oldCurlDeletePattern, curlDeletePattern},
		{"[内置] 杀死全部进程", oldKillAllProcessesPattern, killAllProcessesPattern},
		{"[内置] 清空防火墙规则", oldFlushFirewallPattern, flushFirewallPattern},
		{"[内置] 破坏性系统命令", v4DestructiveSystemCommandsPattern, destructiveSystemCommandsPattern},
		{"[内置] Python HTTP 客户端 DELETE（requests/httpx/aiohttp）", oldPythonHTTPDeletePattern, pythonHTTPDeletePattern},
		{"[内置] 脚本中声明 HTTP DELETE 方法（JS/通用）", oldJSDeleteMethodPattern, jsDeleteMethodPattern},
	}
	for _, u := range upgrades {
		if _, err := d.Exec(
			`UPDATE intercept_rules SET pattern = $1 WHERE name = $2 AND pattern = $3`,
			u.newPattern, u.name, u.oldPattern,
		); err != nil {
			return fmt.Errorf("rule %q: %w", u.name, err)
		}
	}
	return d.SetSetting("intercept_default_rules_v5", "done")
}

// seedDefaultInterceptRulesV6 narrows "[内置] 删除系统关键目录" in place so bare
// "/" no longer matches unrelated absolute paths (e.g. /workspace/testfile,
// /tmp/x) and critical directory names require a boundary (/etcetera_scratch no
// longer matches /etc). Untouched rows matching the old seed text are updated;
// operator edits, disabled flags, and deleted rows remain untouched.
func (d *DB) seedDefaultInterceptRulesV6() error {
	if v, _, _ := d.GetSetting("intercept_default_rules_v6"); v == "done" {
		return nil
	}
	if _, err := d.Exec(
		`UPDATE intercept_rules SET pattern = $1 WHERE name = $2 AND pattern = $3`,
		deleteCriticalSystemDirsPattern, "[内置] 删除系统关键目录", oldDeleteCriticalSystemDirsPattern,
	); err != nil {
		return fmt.Errorf("rule %q: %w", "[内置] 删除系统关键目录", err)
	}
	return d.SetSetting("intercept_default_rules_v6", "done")
}
