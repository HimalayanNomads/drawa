package live

import (
	"testing"
	"time"
)

// /usage's summary lines, in the CLI's older wording (" at ") and its newer one (a comma): both must parse.
func TestAddUsage(t *testing.T) {
	now := time.Date(2026, 10, 31, 12, 0, 0, 0, time.UTC)
	for _, text := range []string{
		"Current session: 17% used · resets Oct 31 at 6:15pm (UTC)\nCurrent week (all models): 47% used · resets Nov 5 at 1am (UTC)\n",
		"Current session: 17% used · resets Oct 31, 6:15pm (UTC)\nCurrent week (all models): 47% used · resets Nov 5, 1am (UTC)\nCurrent week (Fable): 0% used · resets Nov 5, 1:45am (UTC)\n",
		// a per-model week listed first still loses to the all-models one
		"Current week (Fable): 0% used · resets Nov 5, 1:45am (UTC)\nCurrent session: 17% used · resets Oct 31, 6:15pm (UTC)\nCurrent week (all models): 47% used · resets Nov 5, 1am (UTC)\n",
	} {
		out := map[string]any{}
		addUsage(out, text, now)
		if out["usageUtil"] != 0.17 || out["weeklyUtil"] != 0.47 {
			t.Fatalf("utilization: got %v / %v from %q", out["usageUtil"], out["weeklyUtil"], text)
		}
		if want := time.Date(2026, 10, 31, 18, 15, 0, 0, time.UTC).Unix(); out["usageResetAt"] != want {
			t.Fatalf("session reset: got %v, want %v", out["usageResetAt"], want)
		}
		if want := time.Date(2026, 11, 5, 1, 0, 0, 0, time.UTC).Unix(); out["weeklyResetAt"] != want {
			t.Fatalf("weekly reset (all models, not the per-model one): got %v, want %v", out["weeklyResetAt"], want)
		}
	}
}
