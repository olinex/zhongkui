package config

import (
	"strings"
	"testing"

	"github.com/creasty/defaults"
)

// TestDefaultContentSecurityPolicyIsStrict 守住默认 CSP：不允许通配来源、内联脚本与 eval。
// 该检查防止后续调整默认值时把 XSS 防线悄悄放开。
func TestDefaultContentSecurityPolicyIsStrict(t *testing.T) {
	cfg := &Config{}
	if err := defaults.Set(cfg); err != nil {
		t.Fatalf("set defaults: %v", err)
	}
	csp := cfg.Secure.ContentSecurityPolicy

	for _, required := range []string{
		"default-src 'self'",
		"script-src 'self'",
		"connect-src 'self'",
		"frame-ancestors 'none'",
	} {
		if !strings.Contains(csp, required) {
			t.Fatalf("default CSP missing %q: %s", required, csp)
		}
	}
	for _, forbidden := range []string{
		"script-src *",
		"script-src-elem",
		"'unsafe-eval'",
		"connect-src *",
		"default-src *",
	} {
		if strings.Contains(csp, forbidden) {
			t.Fatalf("default CSP must not contain %q: %s", forbidden, csp)
		}
	}
}

// TestDefaultCookieConfigIsHostOnly 守住令牌 Cookie 的默认作用域与 HttpOnly：
// 令牌已改为 HttpOnly Cookie 单轨，Domain 写死开发域名或关闭 HttpOnly 都会直接削弱认证安全。
func TestDefaultCookieConfigIsHostOnly(t *testing.T) {
	cfg := &Config{}
	if err := defaults.Set(cfg); err != nil {
		t.Fatalf("set defaults: %v", err)
	}
	if cfg.Auth.Cookie.Domain != "" {
		t.Fatalf("cookie domain default = %q, want empty (host-only)", cfg.Auth.Cookie.Domain)
	}
	if !cfg.Auth.Cookie.HttpOnly {
		t.Fatal("cookie httpOnly must default to true")
	}
	if cfg.Auth.TokenMaxLifetime <= 0 {
		t.Fatalf("tokenMaxLifetime default = %v, want positive duration", cfg.Auth.TokenMaxLifetime)
	}
}
