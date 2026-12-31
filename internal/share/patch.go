package share

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

var hunkRe = regexp.MustCompile(`^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@`)

type hunkLine struct {
	kind byte // ' ', '-', '+'
	text string
}

type hunk struct {
	oldStart, oldCount int
	lines              []hunkLine
	oldNoEOL, newNoEOL bool // a "\ No newline at end of file" after its old / new side's last line
}

var errBadLine = errors.New("a line inside a hunk doesn't start with ' ', '-' or '+': redo the diff (a context line needs its leading space)")

const maxFuzz = 200 // lines a hunk may have drifted from where its header says

// ApplyPatch applies a unified diff for one file to original and returns the new text. Context must match the file
// (trailing whitespace aside); a hunk may sit up to maxFuzz lines from where its header puts it, since agents often
// miscount. A diff touching more than one file is refused: propose_edit is one file at a time.
func ApplyPatch(original, diff string) (string, error) {
	diff = unwrap(diff)
	hunks, err := parseHunks(diff)
	if err != nil {
		return "", err
	}
	lines, endsNL := splitLines(original)
	// an agent's diff often leaves out the \r at the end of a CRLF file's lines: the lines it adds then take the
	// file's. One that has them (git's own, from an offline copy) means exactly what it says
	exact := original == "" || strings.Contains(diff, "\r\n")
	eol := ""
	if crlf(lines) {
		eol = "\r"
	}
	var out []string
	cursor := 0
	finalNL := endsNL || original == ""
	for n, h := range hunks {
		var old, add []hunkLine
		for _, line := range h.lines {
			if line.kind != '+' {
				old = append(old, line)
			}
			if line.kind != '-' {
				add = append(add, line)
			}
		}
		want := h.oldStart - 1
		if h.oldCount == 0 && len(old) == 0 {
			want = h.oldStart // a pure insertion's header names the line it goes after
		}
		at := findHunk(lines, old, cursor, want)
		if at < 0 {
			return "", fmt.Errorf("hunk %d (@@ -%d) doesn't match the file: read it again and redo the diff against its current text", n+1, h.oldStart)
		}
		out = append(out, lines[cursor:at]...)
		oldIndex := at
		for _, line := range h.lines {
			switch line.kind {
			case ' ':
				out = append(out, lines[oldIndex]) // the file's own text, whatever whitespace the diff carried
				oldIndex++
			case '-':
				oldIndex++
			case '+':
				if exact || (len(old) > 0 && matchesAt(lines, old, at, false)) {
					out = append(out, line.text)
				} else {
					out = append(out, strings.TrimSuffix(line.text, "\r")+eol)
				}
			}
		}
		cursor = at + len(old)
		if cursor == len(lines) { // this hunk reaches the end of the file: it decides the final newline
			switch {
			case h.newNoEOL:
				finalNL = false
			case h.oldNoEOL:
				finalNL = true
			}
		}
	}
	out = append(out, lines[cursor:]...)
	text := strings.Join(out, "\n")
	if finalNL && len(out) > 0 {
		text += "\n"
	}
	return text, nil
}

// unwrap undoes line ends that aren't the diff's: when every line of it, headers too, ends in \r\n, whatever carried it
// put them there.
func unwrap(diff string) string {
	if n := strings.Count(diff, "\n"); n > 0 && strings.Count(diff, "\r\n") == n {
		return strings.ReplaceAll(diff, "\r\n", "\n")
	}
	return diff
}

// crlf: most of the file's lines end in \r (a Windows file; a lone stray \r doesn't make one).
func crlf(lines []string) bool {
	n := 0
	for _, line := range lines {
		if strings.HasSuffix(line, "\r") {
			n++
		}
	}
	return n > 0 && n*2 >= len(lines)
}

func splitLines(text string) ([]string, bool) {
	if text == "" {
		return nil, false
	}
	endsNL := strings.HasSuffix(text, "\n")
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	return lines, endsNL
}

// findHunk is where old's lines sit in lines, at or after cursor, nearest to want; -1 if nowhere.
func findHunk(lines []string, old []hunkLine, cursor, want int) int {
	for _, loose := range []bool{false, true} {
		for drift := 0; drift <= maxFuzz; drift++ {
			for _, at := range []int{want - drift, want + drift} {
				if at >= cursor && at+len(old) <= len(lines) && matchesAt(lines, old, at, loose) {
					return at
				}
				if drift == 0 {
					break
				}
			}
		}
	}
	return -1
}

func matchesAt(lines []string, old []hunkLine, at int, loose bool) bool {
	for i, line := range old {
		got, want := lines[at+i], line.text
		if loose {
			got, want = strings.TrimRight(got, " \t\r"), strings.TrimRight(want, " \t\r")
		}
		if got != want {
			return false
		}
	}
	return true
}

// errDelete: written, it would leave an empty file behind, and the agent would hear that the file is gone.
var errDelete = errors.New("propose_edit can't delete a file: ask the user to have the host delete it")

func parseHunks(diff string) ([]hunk, error) {
	var hunks []hunk
	var current *hunk
	var blanks []hunkLine        // after the lines the header promised
	oldLeft, newLeft := 0, 0     // lines the current hunk's header says are still to come
	headers, stopped := 0, false // stopped: at text after the diff
	for _, line := range strings.Split(strings.TrimRight(diff, "\n"), "\n") {
		inCount := current != nil && (oldLeft > 0 || newLeft > 0)
		if m := hunkRe.FindStringSubmatch(line); m != nil { // even when the last header promised more lines: a hunk's own never start with @@
			start, _ := strconv.Atoi(m[1])
			oldLeft, newLeft = 1, 1
			if m[2] != "" {
				oldLeft, _ = strconv.Atoi(m[2])
			}
			if m[4] != "" {
				newLeft, _ = strconv.Atoi(m[4])
			}
			hunks = append(hunks, hunk{oldStart: start, oldCount: oldLeft})
			current, stopped, blanks = &hunks[len(hunks)-1], false, nil
			continue
		}
		if !inCount && (strings.HasPrefix(line, "--- ") || strings.HasPrefix(line, "diff ")) {
			// a file header: once the counts are used up, these can't be the hunk's own lines
			if strings.HasPrefix(line, "--- ") {
				if headers++; headers > 1 || len(hunks) > 0 {
					return nil, errors.New("the diff changes more than one file (propose one at a time), or a hunk's @@ line counts too few lines")
				}
			}
			current, stopped, blanks = nil, false, nil
			continue
		}
		// more changes after it: that text was a line of the hunk, and leaving the rest out would write half of the edit
		if stopped && line != "" && (line[0] == '+' || line[0] == '-') {
			return nil, errBadLine
		}
		if current == nil {
			if strings.HasPrefix(line, "+++ /dev/null") {
				return nil, errDelete
			}
			continue // the rest of a header: +++, index, new file mode
		}
		switch {
		case strings.HasPrefix(line, `\`):
			if n := len(current.lines); n > 0 {
				switch current.lines[n-1].kind {
				case '+':
					current.newNoEOL = true
				case '-':
					current.oldNoEOL = true
				default:
					current.newNoEOL, current.oldNoEOL = true, true
				}
			}
			continue
		case line == "" || line == "\r": // a blank context line whose leading space an editor stripped
			if !inCount { // or only a gap before the next hunk: the hunk's own if more of its lines follow
				blanks = append(blanks, hunkLine{' ', line})
				continue
			}
			line = " " + line
		case line[0] != ' ' && line[0] != '-' && line[0] != '+':
			current, stopped, blanks = nil, true, nil
			continue
		}
		current.lines = append(append(current.lines, blanks...), hunkLine{line[0], line[1:]})
		blanks = nil
		if line[0] != '+' {
			oldLeft--
		}
		if line[0] != '-' {
			newLeft--
		}
	}
	if len(hunks) == 0 {
		return nil, errors.New("no hunks found: send a unified diff (lines starting @@, then ' ', '-' and '+')")
	}
	for _, h := range hunks {
		if len(h.lines) == 0 {
			return nil, errors.New("a hunk has no lines")
		}
	}
	return hunks, nil
}
