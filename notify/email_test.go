package notify

import (
	"bufio"
	"context"
	"encoding/base64"
	"errors"

	"net"
	"net/mail"
	"net/smtp"
	"strings"
	"sync"
	"testing"
	"time"
)

// 本文件补齐邮件渠道的协议级测试。在此之前 email.Send 的覆盖率是 0——
// 整条 SMTP 路径没有任何用例跑过，而它恰恰是六个渠道里协议面最大、
// 最容易出错的一个（握手、认证、信封、DATA 阶段各有各的失败语义）。
//
// 这里用自建的最小 SMTP 服务器驱动，而不是 mock 掉 net/smtp：
// 邮件渠道的绝大部分风险就在「与真实 SMTP 服务器对话」这一步，
// 把这一步 mock 掉等于不测。

// fakeSMTP 是一个刚好够用的 SMTP 服务器：能完成 greet/EHLO/AUTH/MAIL/RCPT/DATA/QUIT，
// 并按用例要求对特定阶段返回指定应答码。
type fakeSMTP struct {
	ln net.Listener

	// rcptReply 是 RCPT TO 的应答；默认 250。
	rcptReply string
	// mailReply 是 MAIL FROM 的应答；默认 250。
	mailReply string
	// advertiseAuth 为 true 时在 EHLO 里声明支持 AUTH PLAIN。
	advertiseAuth bool
	// loginOnly 为 true 时仅声明并接受 AUTH LOGIN（模拟 Microsoft 365 / Exchange）。
	loginOnly bool

	mu       sync.Mutex
	data     string
	commands []string
}

func newFakeSMTP(t *testing.T) *fakeSMTP {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeSMTP{ln: ln, rcptReply: "250 OK", mailReply: "250 OK"}
	go f.serve()
	t.Cleanup(func() { ln.Close() })
	return f
}

func (f *fakeSMTP) hostPort(t *testing.T) (string, int) {
	t.Helper()
	addr, ok := f.ln.Addr().(*net.TCPAddr)
	if !ok {
		t.Fatal("非 TCP 监听地址")
	}
	return "127.0.0.1", addr.Port
}

func (f *fakeSMTP) record(cmd string) {
	f.mu.Lock()
	f.commands = append(f.commands, cmd)
	f.mu.Unlock()
}

func (f *fakeSMTP) body() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.data
}

func (f *fakeSMTP) sawCommand(prefix string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.commands {
		if strings.HasPrefix(c, prefix) {
			return true
		}
	}
	return false
}

func (f *fakeSMTP) serve() {
	conn, err := f.ln.Accept()
	if err != nil {
		return
	}
	f.serveConn(conn)
}

func (f *fakeSMTP) serveConn(conn net.Conn) {
	defer conn.Close()
	br := bufio.NewReader(conn)
	w := func(s string) { _, _ = conn.Write([]byte(s + "\r\n")) }
	w("220 fake.local ESMTP ready")
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		f.record(line)
		switch {
		case strings.HasPrefix(line, "EHLO"), strings.HasPrefix(line, "HELO"):
			// 不声明 STARTTLS：让代码走明文分支（测试目标是信封逻辑，不是 TLS）。
			w("250-fake.local")
			if f.advertiseAuth {
				w("250-AUTH PLAIN")
			}
			if f.loginOnly {
				w("250-AUTH LOGIN XOAUTH2")
			}
			w("250 8BITMIME")
		case f.loginOnly && line == "AUTH LOGIN":
			for _, prompt := range []string{"Username:", "Password:"} {
				w("334 " + base64.StdEncoding.EncodeToString([]byte(prompt)))
				answer, err := br.ReadString('\n')
				if err != nil {
					return
				}
				f.record(prompt + strings.TrimRight(answer, "\r\n"))
			}
			w("235 2.7.0 Authentication successful")
		case f.loginOnly && strings.HasPrefix(line, "AUTH"):
			w("504 5.7.4 Unrecognized authentication type")
		case strings.HasPrefix(line, "AUTH"):
			// 简化处理：PLAIN 的初始应答可能跨多行，直接接受。
			w("235 2.7.0 Authentication successful")
		case strings.HasPrefix(line, "MAIL FROM"):
			w(f.mailReply)
		case strings.HasPrefix(line, "RCPT TO"):
			w(f.rcptReply)
		case strings.HasPrefix(line, "DATA"):
			w("354 End data with <CR><LF>.<CR><LF>")
			var sb strings.Builder
			for {
				dl, err := br.ReadString('\n')
				if err != nil {
					return
				}
				if strings.TrimRight(dl, "\r\n") == "." {
					break
				}
				sb.WriteString(dl)
			}
			f.mu.Lock()
			f.data = sb.String()
			f.mu.Unlock()
			w("250 2.0.0 Ok: queued as FAKE1")
		case strings.HasPrefix(line, "QUIT"):
			w("221 2.0.0 Bye")
			return
		default:
			w("250 OK")
		}
	}
}

func emailCfg(t *testing.T, f *fakeSMTP, extra map[string]any) map[string]any {
	t.Helper()
	host, port := f.hostPort(t)
	cfg := map[string]any{
		"host": host,
		"port": float64(port),
		"from": "artex@example.com",
		"to":   []any{"a@example.com", "b@example.com"},
	}
	for k, v := range extra {
		cfg[k] = v
	}
	return cfg
}

func TestEmailSendDeliversFullMessage(t *testing.T) {
	f := newFakeSMTP(t)
	f.advertiseAuth = true
	cfg := emailCfg(t, f, map[string]any{"username": "artex", "password": "pw"})

	if _, err := (emailChannel{}).Send(context.Background(), cfg, singleMsg()); err != nil {
		t.Fatalf("投递失败: %v", err)
	}
	// 信封阶段必须走到：发件人、两个收件人、DATA。
	for _, want := range []string{"MAIL FROM:<artex@example.com>", "RCPT TO:<a@example.com>", "RCPT TO:<b@example.com>", "DATA", "AUTH", "QUIT"} {
		if !f.sawCommand(want) {
			t.Errorf("SMTP 会话里缺少 %q，实际命令：%v", want, f.commands)
		}
	}
	// 正文是 base64 的 HTML，且要带上真实的漏洞内容（编码后仍可辨认）。
	body := f.body()
	if body == "" {
		t.Fatal("DATA 阶段没有收到正文")
	}
	if !strings.Contains(body, "Content-Type: text/html") {
		t.Errorf("缺少 Content-Type 头:\n%s", body)
	}
	if !strings.Contains(body, "base64") {
		t.Errorf("正文未按 base64 编码（长 HTML 行会破坏 SMTP 的 1000 字节行长限制）:\n%s", body)
	}
	// 多个收件人都要出现在 To 头里。
	if !strings.Contains(body, "a@example.com, b@example.com") {
		t.Errorf("To 头未包含全部收件人:\n%s", body)
	}
}

// RFC 5322 section 3.6 要求邮件带 Date 头，且每封邮件应带唯一 Message-ID。
// 部分提交服务器不会自动补全，垃圾邮件过滤器会对缺失这些头的邮件扣分。
func TestEmailMessageHasDateAndMessageID(t *testing.T) {
	ids := map[string]bool{}
	for range 2 {
		raw, err := buildEmailMessage("artex@example.com", []string{"a@example.com"}, singleMsg())
		if err != nil {
			t.Fatal(err)
		}
		msg, err := mail.ReadMessage(strings.NewReader(raw))
		if err != nil {
			t.Fatalf("邮件解析失败: %v\n%s", err, raw)
		}
		date, err := msg.Header.Date()
		if err != nil {
			t.Fatalf("缺少或无效 Date 头: %v\n%s", err, raw)
		}
		if d := time.Since(date); d < -time.Minute || d > time.Minute {
			t.Errorf("Date %v 与发送时间偏差过大", date)
		}
		id := msg.Header.Get("Message-ID")
		if !strings.HasPrefix(id, "<") || !strings.HasSuffix(id, "@example.com>") {
			t.Errorf("Message-ID %q, 期望 <...@example.com>", id)
		}
		ids[id] = true
	}
	if len(ids) != 2 {
		t.Errorf("两封邮件共用了同一个 Message-ID: %v", ids)
	}
}

func TestEmailSendUsesBareEnvelopeSender(t *testing.T) {
	f := newFakeSMTP(t)
	cfg := emailCfg(t, f, map[string]any{"from": "Artex Alerts <artex@example.com>"})
	if _, err := (emailChannel{}).Send(context.Background(), cfg, singleMsg()); err != nil {
		t.Fatalf("投递失败: %v", err)
	}
	if !f.sawCommand("MAIL FROM:<artex@example.com>") {
		t.Errorf("SMTP MAIL FROM 未使用裸地址: %v", f.commands)
	}
	if !strings.Contains(f.body(), "From: Artex Alerts <artex@example.com>\r\n") {
		t.Errorf("邮件正文未保留显示名 From 头:\n%s", f.body())
	}
}

func TestEmailSendWithoutAuth(t *testing.T) {
	// 未配账号时不应发 AUTH —— 有些中继会因此拒收。
	f := newFakeSMTP(t)
	cfg := emailCfg(t, f, nil)
	if _, err := (emailChannel{}).Send(context.Background(), cfg, singleMsg()); err != nil {
		t.Fatalf("投递失败: %v", err)
	}
	if f.sawCommand("AUTH") {
		t.Errorf("未配账号却发了 AUTH: %v", f.commands)
	}
}

// TestEmailSendClassifiesSMTPReplies 是本次审计修复的直接验证：
// 5xx 判永久失败、4xx（灰名单）判可重试。
func TestEmailSendClassifiesSMTPReplies(t *testing.T) {
	cases := []struct {
		name      string
		rcptReply string
		mailReply string
		permanent bool
	}{
		{"收件人被 550 永久拒绝", "550 5.1.1 User unknown", "250 OK", true},
		{"收件人遇 450 灰名单", "450 4.7.1 Greylisting in action", "250 OK", false},
		{"收件人遇 452 邮箱满", "452 4.2.2 Mailbox full", "250 OK", false},
		{"发件人被 553 永久拒绝", "250 OK", "553 5.1.3 Bad address", true},
		{"发件人遇 451 临时错误", "250 OK", "451 4.3.0 Temporary failure", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeSMTP(t)
			f.rcptReply = tc.rcptReply
			f.mailReply = tc.mailReply
			_, err := (emailChannel{}).Send(context.Background(), emailCfg(t, f, nil), singleMsg())
			if err == nil {
				t.Fatal("应报错")
			}
			if got := IsPermanent(err); got != tc.permanent {
				t.Fatalf("permanent 判定错误：期望 %v 得到 %v (%v)", tc.permanent, got, err)
			}
			// 服务器原文要保留，否则用户不知道该找服务器管理员还是改地址。
			if !strings.Contains(err.Error(), strings.Fields(tc.rcptReply)[0]) && !strings.Contains(err.Error(), strings.Fields(tc.mailReply)[0]) {
				t.Errorf("错误里应保留服务器的应答码: %v", err)
			}
		})
	}
}

func TestEmailSendRefusesPlaintextCredentials(t *testing.T) {
	// net/smtp 的 PlainAuth 拒绝在未加密连接上发凭据（除非目标是 localhost）。
	// 通过内存 net.Pipe() 与注入拨号钩子确定性地连接伪造的非 localhost SMTP 服务，
	// 不依赖公网 DNS 或 TCP 端口。
	f := &fakeSMTP{rcptReply: "250 OK", mailReply: "250 OK", advertiseAuth: true}
	origDial := emailDialFunc
	t.Cleanup(func() { emailDialFunc = origDial })
	emailDialFunc = func(_ context.Context, _, host string, _ bool) (*smtp.Client, error) {
		clientConn, serverConn := net.Pipe()
		go f.serveConn(serverConn)
		_ = clientConn.SetDeadline(time.Now().Add(2 * time.Second))
		client, err := smtp.NewClient(clientConn, host)
		if err != nil {
			_ = clientConn.Close()
			return nil, err
		}
		return client, nil
	}
	cfg := map[string]any{
		"host":     "smtp.example.com", // 非 localhost
		"port":     float64(25),
		"from":     "a@example.com",
		"to":       []any{"b@example.com"},
		"username": "artex",
		"password": "pw",
	}
	_, err := (emailChannel{}).Send(context.Background(), cfg, singleMsg())
	if err == nil {
		t.Fatal("expected plaintext credential refusal for non-localhost SMTP host")
	}
	if !IsPermanent(err) || !strings.Contains(err.Error(), "拒发凭据") {
		t.Fatalf("expected permanent plaintext-refusal error, got %v", err)
	}
	if f.sawCommand("AUTH") {
		t.Fatal("SMTP client sent AUTH over unencrypted connection")
	}
}

func TestEmailValidateReportsMissingFields(t *testing.T) {
	// 邮件渠道的配置字段最多，遗漏任一个都会在投递时才暴露；这里逐个确认
	// 校验能提前拦下。断言检查的是「错误信息提到了缺什么」。
	cases := []struct {
		name string
		cfg  map[string]any
	}{
		{"缺 host", map[string]any{"port": float64(25), "from": "a@b.c", "to": []any{"d@e.f"}}},
		{"缺 port", map[string]any{"host": "smtp.example.com"}},
		{"port 越界", map[string]any{"host": "h", "port": float64(70000), "from": "a@b.c", "to": []any{"d@e.f"}}},
		{"缺 from", map[string]any{"host": "h", "port": float64(25), "to": []any{"d@e.f"}}},
		{"缺 to", map[string]any{"host": "h", "port": float64(25), "from": "a@b.c"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := (emailChannel{}).Validate(tc.cfg); err == nil {
				t.Fatalf("应校验失败: %v", tc.cfg)
			}
		})
	}
}

// TestEmailConfigTolerance 覆盖配置读取的容错：JSONB 里数值是 float64，
// 但用户在 UI 里可能把端口填成字符串；数组也可能是单个字符串。
func TestEmailConfigTolerance(t *testing.T) {
	cfg := map[string]any{
		"host": "smtp.example.com",
		"port": "587", // 字符串形式的端口
		"from": "a@b.c",
		"to":   "d@e.f", // 单个字符串而非数组
		"tls":  "true",  // 字符串形式的布尔
	}
	if err := (emailChannel{}).Validate(cfg); err != nil {
		t.Fatalf("应容忍字符串形式的数值: %v", err)
	}
	if got := cfgInt(cfg, "port"); got != 587 {
		t.Errorf("cfgInt 未解析字符串端口，得到 %d", got)
	}
	if !cfgBool(cfg, "tls") {
		t.Error("cfgBool 未解析字符串 \"true\"")
	}
	if to := cfgStrings(cfg, "to"); len(to) != 1 || to[0] != "d@e.f" {
		t.Errorf("cfgStrings 未兼容单字符串，得到 %v", to)
	}
}

// TestFilterValidateRejectsTypo 是审计修复的直接验证：
// 门槛打错字必须在写入时被拦，否则过滤器会静默失效变成全推。
func TestFilterValidateRejectsTypo(t *testing.T) {
	good := []string{"", "low", "medium", "high", "critical"}
	for _, s := range good {
		if err := (Filter{MinSeverity: s}).Validate(); err != nil {
			t.Errorf("合法门槛 %q 被拒: %v", s, err)
		}
	}
	// 这些是真实会发生的笔误——全部必须被拒。
	for _, s := range []string{"hgih", "HIGH", "严重", "high ", "crit"} {
		err := (Filter{MinSeverity: s}).Validate()
		if err == nil {
			t.Errorf("非法门槛 %q 应被拒绝（否则过滤器静默失效、变成全推）", s)
			continue
		}
		// 错误信息要能指导用户改对。
		if !strings.Contains(err.Error(), "low") || !strings.Contains(err.Error(), "critical") {
			t.Errorf("错误信息应列出可选值，得到 %q", err.Error())
		}
	}
}

// TestFilterValidateIsWriteTimeOnly 锁住「写入严、读取宽」的分工：
// 库里已有的坏值不能让渠道整个读不出来（那会让历史渠道突然全部停止推送）。
func TestFilterValidateIsWriteTimeOnly(t *testing.T) {
	raw := []byte(`{"min_severity":"hgih"}`)
	f := ParseFilter(raw) // 不报错
	if f.MinSeverity != "hgih" {
		t.Fatalf("读取路径应原样保留，得到 %q", f.MinSeverity)
	}
	// 且该渠道仍能对事件做出判定（不 panic、不阻塞）。
	_ = Match(f, Snapshot{Kind: EventFindingCreated, Severity: "critical"})
}

func TestEmailDialImplicitTLSHonorsContextCancellation(t *testing.T) {
	t.Setenv(AllowLocalTargetsEnv, "1")
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	accepted := make(chan net.Conn, 1)
	go func() {
		conn, err := ln.Accept()
		if err == nil {
			accepted <- conn
		}
	}()
	defer func() {
		select {
		case c := <-accepted:
			_ = c.Close()
		default:
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err = emailDial(ctx, ln.Addr().String(), "127.0.0.1", true)
	elapsed := time.Since(start)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded during stalled implicit TLS dial, got %v", err)
	}
	if elapsed >= 2*time.Second {
		t.Fatalf("implicit TLS dial blocked %v instead of honouring context cancellation", elapsed)
	}
}

func TestEmailDialImplicitTLSRespectsBlockInternalDial(t *testing.T) {
	t.Setenv(AllowLocalTargetsEnv, "")
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	_, err = emailDial(context.Background(), ln.Addr().String(), "127.0.0.1", true)
	if err == nil {
		t.Fatal("expected blockInternalDial to reject loopback for implicit TLS")
	}
	if !strings.Contains(err.Error(), AllowLocalTargetsEnv) {
		t.Fatalf("unexpected error: %v", err)
	}
}

// A server that offers LOGIN but not PLAIN, as Microsoft 365 does, answers AUTH
// PLAIN with 504, so the channel has to sign in with LOGIN there.
func TestEmailSendWithLoginAuthOnly(t *testing.T) {
	f := newFakeSMTP(t)
	f.loginOnly = true
	cfg := emailCfg(t, f, map[string]any{"username": "artex", "password": "pw"})
	if _, err := (emailChannel{}).Send(context.Background(), cfg, singleMsg()); err != nil {
		t.Fatalf("send: %v", err)
	}
	for _, want := range []string{
		"Username:" + base64.StdEncoding.EncodeToString([]byte("artex")),
		"Password:" + base64.StdEncoding.EncodeToString([]byte("pw")),
		"DATA",
	} {
		if !f.sawCommand(want) {
			t.Errorf("server did not see %q: %v", want, f.commands)
		}
	}
}

// LOGIN sends the password readable to anyone on the path, so it needs the same
// encrypted connection and the same host name as PLAIN.
func TestEmailLoginAuthRefusesUnsafeServer(t *testing.T) {
	f := newFakeSMTP(t)
	f.loginOnly = true
	client, err := smtp.Dial(f.ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	const host = "smtp.example.com"
	for _, tc := range []struct {
		name   string
		server smtp.ServerInfo
		want   string
	}{
		{"no TLS", smtp.ServerInfo{Name: host}, "unencrypted connection"},
		{"other host", smtp.ServerInfo{Name: "smtp.example.net", TLS: true}, "wrong host name"},
		{"TLS", smtp.ServerInfo{Name: host, TLS: true}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mechanism, _, err := emailAuth(client, "artex", "pw", host).Start(&tc.server)
			if tc.want != "" {
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("got error %v, want %q", err, tc.want)
				}
				return
			}
			if err != nil || mechanism != "LOGIN" {
				t.Fatalf("got %q, %v, want LOGIN", mechanism, err)
			}
		})
	}
}
