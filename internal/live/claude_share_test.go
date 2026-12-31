package live

import (
	"encoding/json"
	"os"
	"testing"

	"drawa/internal/share"
)

// The CLI is told how long a host's tool may take, or it gives up on a long command.
func TestHostToolsGetTheirTime(t *testing.T) {
	file, err := writeMCPConfig("http://127.0.0.1/mcp", "http://127.0.0.1/share-mcp")
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(file)
	raw, _ := os.ReadFile(file)
	var cfg struct {
		McpServers map[string]struct{ Timeout int64 }
	}
	if json.Unmarshal(raw, &cfg) != nil || cfg.McpServers["drawa_host"].Timeout < share.LongestCall.Milliseconds() {
		t.Errorf("%s", raw)
	}
}
