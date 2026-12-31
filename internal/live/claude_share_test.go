package live

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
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

// Nothing that works on this machine's files or runs commands on it is left to a guest card's agent.
func TestGuestCardsKeepNoLocalTools(t *testing.T) {
	argv := buildArgv(Spec{ShareURL: "http://127.0.0.1/share-mcp"}, "")
	at := slices.Index(argv, "--disallowedTools")
	if at < 0 {
		t.Fatal(argv)
	}
	denied := strings.Split(argv[at+1], ",")
	for _, tool := range []string{"Bash", "PowerShell", "Monitor", "REPL", "Read", "Write", "Edit", "LSP", "EnterWorktree"} {
		if !slices.Contains(denied, tool) {
			t.Errorf("%s is still there", tool)
		}
	}
}
