package codex

import (
	"testing"

	"drawa/internal/share"
)

// Codex gives up on a tool after a minute unless told otherwise, and the host's tests or its owner can take longer.
func TestHostToolsMayTakeLong(t *testing.T) {
	servers := (&server{share: "http://127.0.0.1/share-mcp/x"}).threadConfig()["mcp_servers"].(map[string]any)
	if got, _ := servers["drawa_host"].(map[string]any)["tool_timeout_sec"].(int); float64(got) < share.LongestCall.Seconds() {
		t.Fatalf("tool_timeout_sec is %d", got)
	}
}
