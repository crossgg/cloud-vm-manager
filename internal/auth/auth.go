package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/crossgg/cloud-vm-manager/internal/config"
	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/bcrypt"
)

const SessionCookieName = "vm_manager_session"
const maxLoginFailures = 5

var DefaultTrustedProxyCIDRs = []string{
	"127.0.0.1/32",
	"::1/128",
	"10.0.0.0/8",
	"172.16.0.0/12",
	"192.168.0.0/16",
	"fc00::/7",
}

var loginLockDuration = 15 * time.Minute
var loginFailureWindow = 10 * time.Minute

type LoginEvent struct {
	Success   bool
	Locked    bool
	Username  string
	ClientIP  string
	UserAgent string
	Failures  int
	Time      time.Time
}

type AuthService struct {
	mu           sync.RWMutex
	cfg          config.AuthConfig
	attempts     map[string]*loginAttempt
	trustedCIDRs []netip.Prefix
	onLoginEvent func(LoginEvent)
}

func (a *AuthService) SetOnLoginEvent(fn func(LoginEvent)) {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.onLoginEvent = fn
}

type loginAttempt struct {
	Failures    int
	FirstFailAt time.Time
	LockedUntil time.Time
}

type sessionPayload struct {
	Sub string `json:"sub"`
	Exp int64  `json:"exp"`
	N   string `json:"n"`
}

func NewAuthService(cfg config.AuthConfig) (*AuthService, error) {
	normalized, err := validateAuthConfig(cfg)
	if err != nil {
		return nil, err
	}
	svc := &AuthService{cfg: normalized, attempts: map[string]*loginAttempt{}}
	svc.SetTrustedProxies(DefaultTrustedProxyCIDRs)
	return svc, nil
}

// ResolveTrustedProxiesFromEnv resolves trusted proxy CIDRs from TRUSTED_PROXIES,
// defaulting to loopback and private LAN ranges when unset.
func ResolveTrustedProxiesFromEnv() ([]string, error) {
	raw, set := os.LookupEnv("TRUSTED_PROXIES")
	if !set {
		return append([]string(nil), DefaultTrustedProxyCIDRs...), nil
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.EqualFold(trimmed, "none") || strings.EqualFold(trimmed, "off") || strings.EqualFold(trimmed, "false") {
		return nil, nil
	}
	var out []string
	for _, item := range strings.Split(trimmed, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if _, err := parsePrefixOrIP(item); err != nil {
			return nil, fmt.Errorf("invalid TRUSTED_PROXIES entry %q: %w", item, err)
		}
		out = append(out, item)
	}
	return out, nil
}

func parsePrefixOrIP(s string) (netip.Prefix, error) {
	if p, err := netip.ParsePrefix(s); err == nil {
		return p, nil
	}
	addr, err := netip.ParseAddr(s)
	if err != nil {
		return netip.Prefix{}, err
	}
	return netip.PrefixFrom(addr, addr.BitLen()), nil
}

func (a *AuthService) SetTrustedProxies(proxies []string) {
	if a == nil {
		return
	}
	prefixes := make([]netip.Prefix, 0, len(proxies))
	for _, item := range proxies {
		if p, err := parsePrefixOrIP(strings.TrimSpace(item)); err == nil {
			prefixes = append(prefixes, p)
		}
	}
	a.mu.Lock()
	a.trustedCIDRs = prefixes
	a.mu.Unlock()
}

func (a *AuthService) isTrustedRemote(c *gin.Context) bool {
	if a == nil || c == nil || c.Request == nil {
		return false
	}
	remote := strings.TrimSpace(c.Request.RemoteAddr)
	if remote == "" {
		return false
	}
	host, _, err := net.SplitHostPort(remote)
	if err != nil {
		host = remote
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	a.mu.RLock()
	prefixes := a.trustedCIDRs
	a.mu.RUnlock()
	for _, p := range prefixes {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

func (a *AuthService) Enabled() bool {
	if a == nil {
		return false
	}
	cfg := a.Config()
	return cfg.Enabled
}

func (a *AuthService) Configured() bool {
	if a == nil {
		return true
	}
	return a.Config().HasValidPasswordHash()
}

func (a *AuthService) SetupRequired() bool {
	if a == nil {
		return false
	}
	return !a.Configured()
}

// ValidatePassword checks that password contains at least 4 non-whitespace characters,
// no control characters, and stays within bcrypt's 72-byte limit.
func ValidatePassword(password string) error {
	if strings.ContainsAny(password, "\r\n\x00") {
		return fmt.Errorf("密码不能包含换行或控制字符")
	}
	if len([]byte(password)) > 72 {
		return fmt.Errorf("密码长度不能超过 72 字节")
	}
	nonSpace := 0
	for _, r := range password {
		if !unicode.IsSpace(r) {
			nonSpace++
		}
	}
	if nonSpace < 4 {
		return fmt.Errorf("密码至少需要 4 个非空字符")
	}
	return nil
}

func (a *AuthService) Config() config.AuthConfig {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.cfg
}

func (a *AuthService) UpdateConfig(cfg config.AuthConfig) error {
	normalized, err := validateAuthConfig(cfg)
	if err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.cfg = normalized
	return nil
}

func (a *AuthService) Register(r *gin.Engine) {
	r.GET("/api/auth", a.Status)
	r.POST("/api/login", a.Login)
	r.POST("/api/logout", a.Logout)
}

func (a *AuthService) Middleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		if strings.HasPrefix(c.Request.URL.Path, "/api/") {
			NoStore(c)
		}
		if (a.Enabled() || a.SetupRequired()) && isUnsafeMethod(c.Request.Method) && strings.HasPrefix(c.Request.URL.Path, "/api/") {
			if !a.sameOriginRequest(c) {
				c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "invalid request origin"})
				return
			}
		}
		if a.SetupRequired() && strings.HasPrefix(c.Request.URL.Path, "/api/") && !isSetupEndpoint(c.Request.URL.Path) {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "请先完成首次管理员密码设置", "setup_required": true})
			return
		}
		if !a.Enabled() || !strings.HasPrefix(c.Request.URL.Path, "/api/") || isAuthEndpoint(c.Request.URL.Path) {
			c.Next()
			return
		}
		if _, ok := a.ValidSession(c); !ok {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "authentication required"})
			return
		}
		c.Next()
	}
}

func isSetupEndpoint(path string) bool {
	return path == "/api/auth" || path == "/api/setup"
}

func isAuthEndpoint(path string) bool {
	return path == "/api/auth" || path == "/api/login" || path == "/api/logout" || path == "/api/setup"
}

func isUnsafeMethod(method string) bool {
	return method == http.MethodPost || method == http.MethodPut || method == http.MethodPatch || method == http.MethodDelete
}

func (a *AuthService) sameOriginRequest(c *gin.Context) bool {
	source := c.GetHeader("Origin")
	if source == "" {
		source = c.GetHeader("Referer")
	}
	if source == "" {
		return false
	}

	parsed, err := url.Parse(source)
	if err != nil || parsed.Host == "" {
		return false
	}
	if !strings.EqualFold(parsed.Host, a.requestHost(c)) {
		return false
	}

	requestScheme := a.reqScheme(c)
	if requestScheme == "" {
		return true
	}
	return strings.EqualFold(parsed.Scheme, requestScheme)
}

func (a *AuthService) requestHost(c *gin.Context) string {
	if a.isTrustedRemote(c) {
		if host := c.GetHeader("X-Forwarded-Host"); host != "" {
			return strings.TrimSpace(strings.Split(host, ",")[0])
		}
	}
	return c.Request.Host
}

func (a *AuthService) reqScheme(c *gin.Context) string {
	if a.isTrustedRemote(c) {
		if proto := c.GetHeader("X-Forwarded-Proto"); proto != "" {
			return strings.TrimSpace(strings.Split(proto, ",")[0])
		}
	}
	if c.Request.TLS != nil {
		return "https"
	}
	return "http"
}

func NoStore(c *gin.Context) {
	c.Header("Cache-Control", "no-store, no-cache, must-revalidate, private, max-age=0")
	c.Header("Pragma", "no-cache")
	c.Header("Expires", "0")
}

func (a *AuthService) Status(c *gin.Context) {
	NoStore(c)
	cfg := a.Config()
	configured := a.Configured()
	setupRequired := !configured
	user, authenticated := a.ValidSession(c)
	defaultUser := strings.TrimSpace(cfg.Username)
	if defaultUser == "" {
		defaultUser = "admin"
	}
	c.JSON(http.StatusOK, gin.H{
		"configured":       configured,
		"setup_required":   setupRequired,
		"enabled":          a.Enabled(),
		"authenticated":    !setupRequired && (!a.Enabled() || authenticated),
		"user":             user,
		"default_username": defaultUser,
	})
}

func (a *AuthService) Login(c *gin.Context) {
	NoStore(c)
	if a.SetupRequired() {
		c.JSON(http.StatusConflict, gin.H{"error": "管理员密码尚未设置，请先完成初始化", "setup_required": true})
		return
	}
	cfg := a.Config()
	if !cfg.Enabled {
		c.JSON(http.StatusOK, gin.H{"success": true})
		return
	}
	if wait, locked := a.loginLocked(c); locked {
		c.Header("Retry-After", fmt.Sprintf("%.0f", wait.Seconds()))
		c.JSON(http.StatusTooManyRequests, gin.H{"error": "too many login attempts, please try again later"})
		return
	}

	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid login request"})
		return
	}
	if subtle.ConstantTimeCompare([]byte(req.Username), []byte(cfg.Username)) != 1 ||
		bcrypt.CompareHashAndPassword([]byte(cfg.PasswordHash), []byte(req.Password)) != nil {
		lockedNow, failures := a.recordLoginFailure(c)
		if lockedNow {
			a.emitLoginEvent(LoginEvent{
				Success:   false,
				Locked:    true,
				Username:  req.Username,
				ClientIP:  c.ClientIP(),
				UserAgent: c.Request.UserAgent(),
				Failures:  failures,
				Time:      time.Now(),
			})
		}
		c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid username or password"})
		return
	}

	a.clearLoginFailures(c)
	if err := a.SetSessionCookie(c, req.Username); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	a.emitLoginEvent(LoginEvent{
		Success:   true,
		Username:  req.Username,
		ClientIP:  c.ClientIP(),
		UserAgent: c.Request.UserAgent(),
		Time:      time.Now(),
	})
	c.JSON(http.StatusOK, gin.H{"success": true})
}

func (a *AuthService) SetSessionCookie(c *gin.Context, username string) error {
	cfg := a.Config()
	token, err := a.NewSessionToken(username)
	if err != nil {
		return err
	}
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     SessionCookieName,
		Value:    token,
		Path:     "/",
		MaxAge:   cfg.SessionHours * 3600,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   cfg.CookieSecure,
	})
	return nil
}

func (a *AuthService) Logout(c *gin.Context) {
	NoStore(c)
	cfg := a.Config()
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     SessionCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   cfg.CookieSecure,
	})
	c.JSON(http.StatusOK, gin.H{"success": true})
}

func (a *AuthService) NewSessionToken(username string) (string, error) {
	cfg := a.Config()
	nonce := make([]byte, 18)
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	payload := sessionPayload{
		Sub: username,
		Exp: time.Now().Add(time.Duration(cfg.SessionHours) * time.Hour).Unix(),
		N:   base64.RawURLEncoding.EncodeToString(nonce),
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	encoded := base64.RawURLEncoding.EncodeToString(data)
	return encoded + "." + signValue(encoded, cfg.SessionSecret), nil
}

func (a *AuthService) ValidSession(c *gin.Context) (string, bool) {
	cfg := a.Config()
	if !cfg.HasValidPasswordHash() {
		return "", false
	}
	if !cfg.Enabled {
		return "", true
	}
	cookie, err := c.Cookie(SessionCookieName)
	if err != nil {
		return "", false
	}
	encoded, sig, ok := strings.Cut(cookie, ".")
	if !ok || !hmac.Equal([]byte(signValue(encoded, cfg.SessionSecret)), []byte(sig)) {
		return "", false
	}
	data, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return "", false
	}
	var payload sessionPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return "", false
	}
	if payload.Sub != cfg.Username || time.Now().Unix() > payload.Exp {
		return "", false
	}
	return payload.Sub, true
}

func signValue(value, secret string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(value))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (a *AuthService) loginAttemptKey(c *gin.Context) string {
	return c.ClientIP()
}

func (a *AuthService) loginLocked(c *gin.Context) (time.Duration, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	attempt, ok := a.attempts[a.loginAttemptKey(c)]
	if !ok || attempt.LockedUntil.IsZero() {
		return 0, false
	}
	now := time.Now()
	if now.After(attempt.LockedUntil) {
		delete(a.attempts, a.loginAttemptKey(c))
		return 0, false
	}
	return time.Until(attempt.LockedUntil), true
}

func (a *AuthService) emitLoginEvent(ev LoginEvent) {
	a.mu.RLock()
	cb := a.onLoginEvent
	a.mu.RUnlock()
	if cb != nil {
		go cb(ev)
	}
}

func (a *AuthService) recordLoginFailure(c *gin.Context) (bool, int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	key := a.loginAttemptKey(c)
	now := time.Now()
	if len(a.attempts) >= 1024 {
		for k, v := range a.attempts {
			if (!v.LockedUntil.IsZero() && now.After(v.LockedUntil)) ||
				(v.LockedUntil.IsZero() && now.Sub(v.FirstFailAt) > loginFailureWindow) {
				delete(a.attempts, k)
			}
		}
	}
	attempt, ok := a.attempts[key]
	if !ok || now.Sub(attempt.FirstFailAt) > loginFailureWindow {
		if !ok && len(a.attempts) >= 10000 {
			return false, 0
		}
		attempt = &loginAttempt{FirstFailAt: now}
		a.attempts[key] = attempt
	}
	wasLocked := !attempt.LockedUntil.IsZero() && now.Before(attempt.LockedUntil)
	attempt.Failures++
	lockedNow := false
	if attempt.Failures >= maxLoginFailures {
		attempt.LockedUntil = now.Add(loginLockDuration)
		lockedNow = !wasLocked
	}
	return lockedNow, attempt.Failures
}

func (a *AuthService) clearLoginFailures(c *gin.Context) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.attempts, a.loginAttemptKey(c))
}

func validateAuthConfig(cfg config.AuthConfig) (config.AuthConfig, error) {
	if !cfg.Enabled {
		return cfg, nil
	}
	if cfg.Username == "" {
		return cfg, fmt.Errorf("auth username is required")
	}
	if cfg.PasswordHash == "" {
		return cfg, fmt.Errorf("auth password_hash is required")
	}
	if cfg.SessionSecret == "" || len(cfg.SessionSecret) < 32 {
		return cfg, fmt.Errorf("auth session_secret must be at least 32 characters")
	}
	if cfg.SessionHours <= 0 {
		cfg.SessionHours = 12
	}
	return cfg, nil
}
