package mcphttp

import (
	"net/http"
	"os"
	"strings"

	"github.com/Autumn-27/artex/internal/httpsecurity"
)

func allowLocalMCP() bool {
	return strings.TrimSpace(os.Getenv("ARTEX_MCP_ALLOW_LOCAL")) == "1"
}

// isExplicitLoopbackURL reports whether the configured MCP server URL host is
// explicitly localhost or a loopback IP literal (127.0.0.0/8 or ::1).
func isExplicitLoopbackURL(rawURL string) bool {
	return httpsecurity.IsExplicitLoopbackURL(rawURL)
}

// checkDialAddress enforces SSRF dial restrictions against the resolved socket
// peer address before connect(2) executes. ARTEX_MCP_ALLOW_LOCAL=1 permits
// loopback targets on non-loopback hostnames (e.g. local bridge aliases) while
// still blocking cloud metadata, link-local, multicast, unspecified, and NAT64.
func checkDialAddress(address string, allowLoopback bool) error {
	return httpsecurity.CheckDialAddress("mcp", address, allowLoopback || allowLocalMCP())
}

func newSSRFTransport(rawURL string, insecure bool) *http.Transport {
	allowLoopback := isExplicitLoopbackURL(rawURL)
	return httpsecurity.NewSafeTransportWithPolicy(httpsecurity.TargetPolicy{
		Prefix:             "mcp",
		AllowLoopback:      allowLoopback || allowLocalMCP(),
		AllowEnvProxy:      true,
		InsecureSkipVerify: insecure,
	})
}
