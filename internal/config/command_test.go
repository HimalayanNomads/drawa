package config

import (
	"slices"
	"testing"
)

func TestSplitCommand(t *testing.T) {
	for _, c := range []struct {
		in, rest []string
		want     string
	}{
		{[]string{"start", "/a"}, []string{"/a"}, "start"},
		{[]string{"--net", "start"}, []string{"--net"}, "start"},
		{[]string{"./start"}, []string{"./start"}, ""},
		{[]string{"/a", "stop"}, []string{"/a", "stop"}, ""},
	} {
		if got, rest := splitCommand(c.in); got != c.want || !slices.Equal(rest, c.rest) {
			t.Errorf("%v: %q %v, want %q %v", c.in, got, rest, c.want, c.rest)
		}
	}
}
