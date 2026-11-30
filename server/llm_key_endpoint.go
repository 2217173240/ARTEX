package server

import (
	"errors"
	"net/url"
	"strings"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/norma/llm"
)

// 已存密钥仅复用于相同协议认证方式、完整基础路径与代理路由。
func sameLLMKeyEndpoint(a, b agent.Config) bool {
	family := func(f llm.Format) llm.Format {
		if f == llm.FormatOpenAIResponses {
			return llm.FormatOpenAI
		}
		return f
	}
	if family(a.Format) != family(b.Format) {
		return false
	}
	aURL, okA := canonicalEndpointURL(llm.ResolveBaseURL(a.Format, a.BaseURL), false)
	bURL, okB := canonicalEndpointURL(llm.ResolveBaseURL(b.Format, b.BaseURL), false)
	if !okA || !okB || aURL != bURL {
		return false
	}
	pa, okPA := canonicalProxyEndpoint(a.Proxy)
	pb, okPB := canonicalProxyEndpoint(b.Proxy)
	return okPA && okPB && pa == pb
}

func canonicalProxyEndpoint(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", true
	}
	return canonicalEndpointURL(raw, true)
}

func canonicalEndpointURL(raw string, allowSocks5 bool) (string, bool) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", false
	}
	u.Scheme = strings.ToLower(u.Scheme)
	if u.Host == "" || strings.HasSuffix(u.Host, ":") || u.Opaque != "" {
		return "", false
	}
	switch u.Scheme {
	case "http", "https":
	case "socks5":
		if !allowSocks5 {
			return "", false
		}
	default:
		return "", false
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return "", false
	}
	port := u.Port()
	if (u.Scheme == "https" && port == "443") || (u.Scheme == "http" && port == "80") || (u.Scheme == "socks5" && port == "1080") {
		port = ""
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port != "" {
		host += ":" + port
	}
	u.Host = host
	return u.String(), true
}

func resolveLLMKey(target agent.Config, profile, global *agent.Config) (string, error) {
	if key := strings.TrimSpace(target.APIKey); key != "" {
		return key, nil
	}
	withheld := false
	for _, stored := range []*agent.Config{profile, global} {
		if stored == nil || strings.TrimSpace(stored.APIKey) == "" {
			continue
		}
		if sameLLMKeyEndpoint(target, *stored) {
			return strings.TrimSpace(stored.APIKey), nil
		}
		withheld = true
	}
	if withheld {
		return "", errors.New("当前目标端点与已存 API Key 的端点不一致，请为当前目标输入 API Key")
	}
	return "", errors.New("当前目标端点未提供 API Key")
}
