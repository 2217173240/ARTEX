package server

import (
	"crypto/rand"
	"crypto/subtle"
	"fmt"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/golang-jwt/jwt/v5"
	"golang.org/x/crypto/bcrypt"
)

const (
	jwtKeyFilename = "jwt.key"
	authPassKey    = "auth.password_hash"
	jwtTTL         = 7 * 24 * time.Hour
	keyChars       = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"

	// 下限与 setup 页的前端校验一致——校验只放在前端等于没放，直接打 API 就能
	// 绕过。上限是 bcrypt 的硬限制：超过 72 字节 GenerateFromPassword 会返回
	// ErrPasswordTooLong，提前挡掉好过让用户收到一句含义不明的「密码加密失败」。
	minPasswordRunes = 8
	maxPasswordBytes = 72
)

// errDataSourceUnavailable 是密码相关读操作失败时统一的回复。这些 handler 绝不能
// 把"读不到"当成"没有设置"：authInit 曾因此在数据库报错时放行，让未认证请求覆盖
// 掉已有的管理员密码。
const errDataSourceUnavailable = "数据源暂时不可用，请稍后重试"

// validatePassword 返回空串表示通过，否则返回可直接展示给用户的中文原因。
func validatePassword(pw string) string {
	if utf8.RuneCountInString(pw) < minPasswordRunes {
		return fmt.Sprintf("密码长度至少 %d 位", minPasswordRunes)
	}
	if len(pw) > maxPasswordBytes {
		return fmt.Sprintf("密码长度不能超过 %d 字节", maxPasswordBytes)
	}
	return ""
}

// loadOrCreateJWTKey reads the 32-byte signing key from keyDir/jwt.key. keyDir is
// the project base dir (next to the executable), NOT the browsable workspace root
// (dataDir) — the signing key must never be listable/downloadable via the file
// manager. Legacy installs kept it at dataDir/jwt.key; if present there and not yet
// at the new location, it is migrated (base key preserved) and
// the old file removed so it disappears from the workspace. On first run a random
// key is generated and persisted.
func loadOrCreateJWTKey(keyDir, dataDir string, legacyKeyDirs ...string) ([]byte, error) {
	if err := os.MkdirAll(keyDir, 0700); err != nil {
		return nil, err
	}
	path := filepath.Join(keyDir, jwtKeyFilename)
	readKey := func() ([]byte, error) {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		// An existing key file (e.g. restored from backup) may be group- or
		// world-readable; tighten it to 0600, while leaving owner-only modes
		// (0600 or 0400 on read-only mounts) untouched to avoid EROFS.
		if fi, statErr := os.Stat(path); statErr != nil {
			return nil, fmt.Errorf("stat jwt key: %w", statErr)
		} else if perm := fi.Mode().Perm(); perm&0o077 != 0 || perm&0o400 == 0 {
			if err := os.Chmod(path, 0o600); err != nil {
				return nil, fmt.Errorf("chmod jwt key: %w", err)
			}
		}
		key := []byte(strings.TrimSpace(string(data)))
		if len(key) < 32 {
			return nil, fmt.Errorf("existing jwt.key is invalid; file preserved")
		}
		return key, nil
	}
	if key, err := readKey(); err == nil {
		if err := cleanupMatchingLegacyKeys(path, key, append(append([]string{}, legacyKeyDirs...), dataDir)); err != nil {
			return nil, err
		}
		return key, nil
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	// Preserve the legacy key while moving its delivery location outside the
	// workspace. Exclusive publication cannot overwrite a concurrent startup.
	seen := map[string]bool{}
	primary, err := canonicalAuthPath(path)
	if err != nil {
		return nil, err
	}
	seen[primary] = true
	for _, dir := range append(append([]string{}, legacyKeyDirs...), dataDir) {
		legacy := filepath.Join(dir, jwtKeyFilename)
		canonical, err := canonicalAuthPath(legacy)
		if err != nil {
			return nil, err
		}
		if seen[canonical] {
			continue
		}
		seen[canonical] = true
		if data, err := os.ReadFile(legacy); err == nil {
			if len(strings.TrimSpace(string(data))) < 32 {
				return nil, fmt.Errorf("legacy jwt.key is invalid; file preserved")
			}
			created, err := publishPrivateAuthFile(keyDir, jwtKeyFilename, data)
			if err != nil {
				return nil, err
			}
			if created {
				if err := os.Remove(legacy); err != nil && !os.IsNotExist(err) {
					return nil, fmt.Errorf("remove migrated JWT key %s: %w", legacy, err)
				}
				log.Printf("[auth] JWT key 已从 %s 迁移到 %s（移出可浏览工作区）", legacy, path)
			}
			return readKey()
		} else if !os.IsNotExist(err) {
			return nil, err
		}
	}
	buf := make([]byte, 32)
	for i := range buf {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(keyChars))))
		if err != nil {
			return nil, fmt.Errorf("generate jwt key: %w", err)
		}
		buf[i] = keyChars[n.Int64()]
	}
	created, err := publishPrivateAuthFile(keyDir, jwtKeyFilename, buf)
	if err != nil {
		return nil, err
	}
	if created {
		log.Printf("[auth] 新 JWT key 已写入 %s", path)
	}
	return readKey()
}

// jwtIssuer and jwtAudience go into every new session token. Tokens issued
// before they were added carry neither claim and remain valid until expiry.
const (
	jwtIssuer   = "artex"
	jwtAudience = "artex-api"
)

// signJWT issues a 7-day HS256 token for user ARTEX.
func signJWT(key []byte) (string, error) {
	return jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.RegisteredClaims{
		Issuer:    jwtIssuer,
		Audience:  jwt.ClaimStrings{jwtAudience},
		Subject:   "ARTEX",
		ExpiresAt: jwt.NewNumericDate(time.Now().Add(jwtTTL)),
		IssuedAt:  jwt.NewNumericDate(time.Now()),
	}).SignedString(key)
}

// parseSessionJWT validates signature, HS256 algorithm, expiry, and optional
// iss/aud claims (legacy tokens lacking iss/aud stay valid until expiry).
func parseSessionJWT(tokenStr string, key []byte, opts ...jwt.ParserOption) (*jwt.RegisteredClaims, bool) {
	claims := &jwt.RegisteredClaims{}
	parserOpts := append([]jwt.ParserOption{jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()})}, opts...)
	t, err := jwt.ParseWithClaims(tokenStr, claims, func(*jwt.Token) (any, error) {
		return key, nil
	}, parserOpts...)
	if err != nil || !t.Valid {
		return nil, false
	}
	if claims.Issuer != "" && claims.Issuer != jwtIssuer {
		return nil, false
	}
	if len(claims.Audience) > 0 && !slices.Contains(claims.Audience, jwtAudience) {
		return nil, false
	}
	return claims, true
}

// verifyJWT returns true when tokenStr is a valid, non-expired HS256 token.
func verifyJWT(tokenStr string, key []byte) bool {
	_, ok := parseSessionJWT(tokenStr, key)
	return ok
}

// parseBearerHeader parses an RFC 7235 Authorization: Bearer header with
// case-insensitive scheme matching. It returns isBearer=true whenever the
// Bearer scheme was explicitly supplied (even with an empty token) so callers
// can avoid silently falling back to a browser session cookie.
func parseBearerHeader(header string) (token string, isBearer bool) {
	trimmed := strings.TrimSpace(header)
	if trimmed == "" {
		return "", false
	}
	scheme, rest, ok := strings.Cut(trimmed, " ")
	if !ok {
		return "", strings.EqualFold(trimmed, "Bearer")
	}
	if !strings.EqualFold(scheme, "Bearer") {
		return "", false
	}
	return strings.TrimSpace(rest), true
}

// extractToken reads the JWT from Authorization: Bearer header, or falls back
// to the artex_token HttpOnly cookie when no explicit Bearer header is present.
// Tokens in URLs are deliberately not accepted.
func extractToken(r *http.Request) string {
	if tok, isBearer := parseBearerHeader(r.Header.Get("Authorization")); isBearer {
		return tok
	}
	if c, err := r.Cookie("artex_token"); err == nil && c.Value != "" {
		return c.Value
	}
	return ""
}

// requireAuth wraps h with JWT validation.
// /api/auth/* and /api/health are exempt.
func (s *Server) requireAuth(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !allowBrowserMutation(r) {
			defer guardRejectedAuthBody(w, r)()
			writeErr(w, 403, "请求来源不允许")
			return
		}
		p := r.URL.Path
		if strings.HasPrefix(p, "/api/auth/") || p == "/api/health" {
			h.ServeHTTP(w, r)
			return
		}
		tok := extractToken(r)
		if tok == "" {
			writeErr(w, 401, "未授权")
			return
		}
		if _, ok := s.authenticatedAdminHash(w, r); !ok {
			return
		}
		h.ServeHTTP(w, r)
	})
}

// GET /api/auth/status — reports whether the admin password has been initialised.
// 读失败必须回 503 而不是 initialized:false：前端在 initialized:false 时会把用户
// 送到 /setup 去设置密码（login/page.tsx），把数据库故障包装成 200 等于把用户往
// 覆盖已有密码的路上推。
func (s *Server) authStatus(w http.ResponseWriter, r *http.Request) {
	pg := s.authDatabase(w)
	if pg == nil {
		return
	}
	hash, _, err := pg.GetSetting(authPassKey)
	if err != nil {
		writePublicErr(w, 503, errDataSourceUnavailable)
		return
	}
	writeJSON(w, 200, map[string]any{"initialized": hash != "", "setup_token_required": hash == ""})
}

// POST /api/auth/init — sets the password for the first time; rejected if already set.
func (s *Server) authInit(w http.ResponseWriter, r *http.Request) {
	body := newAuthBody(w, r, authBodyReadTimeout)
	defer body.finish()
	if !s.allowAuthAttempt(w, r) {
		return
	}
	pg := s.authDatabase(w)
	if pg == nil {
		return
	}
	existing, _, err := pg.GetSetting(authPassKey)
	if err != nil {
		writePublicErr(w, 503, errDataSourceUnavailable)
		return
	}
	if existing != "" {
		writeErr(w, 403, "密码已设置")
		return
	}
	var req struct {
		Password   string `json:"password"`
		SetupToken string `json:"setup_token"`
	}
	if !body.decode(&req) {
		return
	}
	if len(s.jwtKey) < 32 || s.setupToken == "" || subtle.ConstantTimeCompare([]byte(req.SetupToken), []byte(s.setupToken)) != 1 {
		writeErr(w, 403, "setup token 无效")
		return
	}
	if req.Password == "" {
		writeErr(w, 400, "密码不能为空")
		return
	}
	if msg := validatePassword(req.Password); msg != "" {
		writeErr(w, 400, msg)
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(req.Password), bcrypt.DefaultCost)
	if err != nil {
		writePublicErr(w, 500, "密码加密失败")
		return
	}
	// 用 INSERT ... ON CONFLICT DO NOTHING 而不是 upsert：上面那次 GetSetting 只是
	// 快速失败路径，真正"仅首次可设"的保证落在主键约束上。bcrypt 要跑几十毫秒，
	// 这期间别的请求完全可能先把密码设好，而读检查本身也可能因故障而失效。
	inserted, err := pg.InsertSettingIfAbsent(authPassKey, string(hash))
	if err != nil {
		writeErr(w, 500, "保存失败: "+err.Error())
		return
	}
	if !inserted {
		writeErr(w, 403, "密码已设置")
		return
	}
	tok, err := s.signAdminJWT(string(hash))
	if err != nil {
		writePublicErr(w, 500, "token 生成失败")
		return
	}
	setAuthCookie(w, r, tok, int(jwtTTL.Seconds()))
	writeJSON(w, 200, map[string]any{"token": tok})
}

// POST /api/auth/change-password — changes the admin password. Requires a valid
// token (this route is under /api/auth/* which requireAuth exempts, so the token
// is validated here) AND the current password.
func (s *Server) authChangePassword(w http.ResponseWriter, r *http.Request) {
	body := newAuthBody(w, r, authBodyReadTimeout)
	defer body.finish()
	hash, authenticated := s.authenticatedAdminHash(w, r)
	if !authenticated {
		return
	}
	if !s.allowPasswordChangeAttempt(w, r) {
		return
	}
	pg := s.m.pg
	var req struct {
		OldPassword string `json:"old_password"`
		NewPassword string `json:"new_password"`
	}
	if !body.decode(&req) {
		return
	}
	if req.NewPassword == "" {
		writeErr(w, 400, "新密码不能为空")
		return
	}
	if msg := validatePassword(req.NewPassword); msg != "" {
		writeErr(w, 400, msg)
		return
	}
	if err := bcrypt.CompareHashAndPassword([]byte(hash), []byte(req.OldPassword)); err != nil {
		writeErr(w, 401, "当前密码错误")
		return
	}
	newHash, err := bcrypt.GenerateFromPassword([]byte(req.NewPassword), bcrypt.DefaultCost)
	if err != nil {
		writePublicErr(w, 500, "密码加密失败")
		return
	}
	updated, err := pg.CompareAndSetSetting(authPassKey, hash, string(newHash))
	if err != nil {
		writeErr(w, 500, "保存失败: "+err.Error())
		return
	}
	if !updated {
		writeErr(w, 409, "密码已变更，请重新登录")
		return
	}
	tok, err := s.signAdminJWT(string(newHash))
	if err != nil {
		writePublicErr(w, 500, "token 生成失败")
		return
	}
	setAuthCookie(w, r, tok, int(jwtTTL.Seconds()))
	writeJSON(w, 200, map[string]any{"ok": true, "token": tok})
}

// POST /api/auth/login — validates username/password and returns a JWT.
func (s *Server) authLogin(w http.ResponseWriter, r *http.Request) {
	body := newAuthBody(w, r, authBodyReadTimeout)
	defer body.finish()
	if !s.allowAuthAttempt(w, r) {
		return
	}
	pg := s.authDatabase(w)
	if pg == nil {
		return
	}
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if !body.decode(&req) {
		return
	}
	if req.Username != "ARTEX" {
		writeErr(w, 401, "用户名或密码错误")
		return
	}
	hash, ok, err := pg.GetSetting(authPassKey)
	if err != nil {
		writePublicErr(w, 503, errDataSourceUnavailable)
		return
	}
	if !ok || hash == "" {
		writeErr(w, 403, "密码未初始化，请先设置密码")
		return
	}
	if err := bcrypt.CompareHashAndPassword([]byte(hash), []byte(req.Password)); err != nil {
		writeErr(w, 401, "用户名或密码错误")
		return
	}
	tok, err := s.signAdminJWT(hash)
	if err != nil {
		writePublicErr(w, 500, "token 生成失败")
		return
	}
	setAuthCookie(w, r, tok, int(jwtTTL.Seconds()))
	writeJSON(w, 200, map[string]any{"token": tok})
}

// Cookies remain opaque to browser JavaScript; CLI clients can still use Bearer.
func setAuthCookie(w http.ResponseWriter, r *http.Request, token string, age int) {
	w.Header().Set("Cache-Control", "no-store")
	http.SetCookie(w, &http.Cookie{Name: "artex_token", Value: token, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https"), MaxAge: age})
}
func (s *Server) authSession(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if _, ok := s.authenticatedAdminHash(w, r); !ok {
		return
	}
	writeJSON(w, 200, map[string]any{"user": map[string]string{"id": "1", "name": "ARTEX", "username": "ARTEX", "email": "", "avatar": "", "role": "operator"}})
}
func (s *Server) authLogout(w http.ResponseWriter, r *http.Request) {
	setAuthCookie(w, r, "", -1)
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// parseOriginHeader validates a browser Origin header strictly: http(s) scheme,
// non-empty host, and no userinfo, path, query, or fragment components.
func parseOriginHeader(raw string) (*url.URL, bool) {
	o, err := url.Parse(raw)
	if err != nil || (o.Scheme != "http" && o.Scheme != "https") || o.Hostname() == "" {
		return nil, false
	}
	if o.User != nil || o.Opaque != "" || o.Path != "" || o.ForceQuery || o.RawQuery != "" || o.Fragment != "" || strings.Contains(raw, "#") {
		return nil, false
	}
	return o, true
}

// hostWithPort normalizes host to lowercase host:port with default port filled
// from scheme, using net.JoinHostPort so IPv6 literals stay bracketed.
func hostWithPort(host, scheme string) string {
	u := url.URL{Host: host}
	port := u.Port()
	if port == "" {
		port = "80"
		if scheme == "https" {
			port = "443"
		}
	}
	return net.JoinHostPort(strings.ToLower(u.Hostname()), port)
}

// Allow same origin and the documented same-host local/LAN development ports.
func allowedBrowserOrigin(r *http.Request, origin string) bool {
	u, ok := parseOriginHeader(origin)
	if !ok {
		return false
	}
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	host := r.Host
	if peer, _, err := net.SplitHostPort(r.RemoteAddr); err == nil && net.ParseIP(peer).IsLoopback() {
		if forwarded := r.Header.Get("X-Forwarded-Host"); forwarded != "" && !strings.Contains(forwarded, ",") {
			host = forwarded
		}
	}
	target, ok := parseOriginHeader(scheme + "://" + host)
	if !ok {
		return false
	}
	if u.Scheme == scheme && hostWithPort(u.Host, u.Scheme) == hostWithPort(target.Host, scheme) {
		return true
	}
	backend, ok := parseOriginHeader("http://" + r.Host)
	if !ok {
		return false
	}
	ip := net.ParseIP(u.Hostname())
	local := strings.EqualFold(u.Hostname(), "localhost") || ip.IsLoopback() || ip.IsPrivate()
	devPort := u.Port() == "3000" || u.Port() == "5173"
	return local && scheme == "http" && u.Scheme == "http" && backend.Port() == "8787" && devPort && strings.EqualFold(u.Hostname(), backend.Hostname())
}
func allowBrowserMutation(r *http.Request) bool {
	if r.Method == "GET" || r.Method == "HEAD" || r.Method == "OPTIONS" {
		return true
	}
	if tok, _ := parseBearerHeader(r.Header.Get("Authorization")); tok != "" {
		return true
	}
	if origin := r.Header.Get("Origin"); origin != "" {
		return allowedBrowserOrigin(r, origin)
	}
	return r.Header.Get("Sec-Fetch-Site") != "cross-site"
}
