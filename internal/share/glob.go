package share

import (
	"path"
	"sort"
	"strings"
	"unicode"
)

// Match reports whether a slash-separated path relative to the root matches pattern, with gitignore-like rules:
//   - a pattern with no slash but a trailing one (".env*", "*.pem", "secrets/") matches any path with a segment
//     matching it, at any depth, and so everything inside that segment;
//   - any other pattern is anchored at the root ("src/**", "web/*.ts", and "/config.yml" or "/secrets/", whose
//     leading slash only anchors them); "**" stands for any number of segments, and a trailing "/" or "/**" means
//     everything inside;
//   - "*", "?" and "[...]" work within one segment, as path.Match.
//
// fold matches case-insensitively, which deny patterns use: on a case-insensitive disk ".ENV" is the same file.
// A pattern path.Match can't parse matches nothing, so checkPattern refuses one before it can reach a denylist.
func Match(pattern, rel string, fold bool) bool {
	if fold {
		pattern, rel = foldName(pattern), foldName(rel)
	}
	anchored := strings.HasPrefix(pattern, "/")
	pattern = strings.TrimPrefix(pattern, "/")
	if pattern == "" {
		return false
	}
	if rel == "" || rel == "." {
		return pattern == "**" || pattern == "**/"
	}
	parts := strings.Split(rel, "/")
	trimmed := strings.TrimSuffix(pattern, "/")
	if !anchored && !strings.Contains(trimmed, "/") && trimmed != "**" {
		for _, part := range parts {
			if ok, _ := path.Match(trimmed, part); ok {
				return true
			}
		}
		return false
	}
	want := strings.Split(trimmed, "/")
	if strings.HasSuffix(pattern, "/") {
		want = append(want, "**") // a folder: everything inside it
	}
	return matchSegments(want, parts)
}

// matchSegments matches pattern segments against path segments; "**" takes zero or more. It walks the pattern once,
// keeping every path position reachable so far, so it takes len(want)*len(parts) steps however many "**" there are
// (a backtracking matcher is exponential in them).
func matchSegments(want, parts []string) bool {
	reach := make([]bool, len(parts)+1) // reach[j]: the pattern so far matches the first j segments
	next := make([]bool, len(parts)+1)
	reach[0] = true
	for _, seg := range want {
		clear(next)
		if seg == "**" {
			for j, ok := range reach {
				next[j] = ok || (j > 0 && next[j-1])
			}
		} else {
			for j := 1; j <= len(parts); j++ {
				if reach[j-1] {
					next[j], _ = path.Match(seg, parts[j-1])
				}
			}
		}
		reach, next = next, reach
	}
	return reach[len(parts)]
}

// matchAny: does any pattern match rel? With deny, case is ignored and a pattern that names a folder ("data/customers")
// covers everything in it, as in .gitignore: a denylist that hides a folder but not its files would only look safe.
func matchAny(patterns []string, rel string, deny bool) bool {
	for _, pattern := range patterns {
		if Match(pattern, rel, deny) || (deny && Match(strings.TrimSuffix(pattern, "/")+"/", rel, true)) {
			return true
		}
	}
	return false
}

func sortStrings(list []string) { sort.Strings(list) }

// ligatures are the letters a Mac's disk takes for several plain ones.
var ligatures = strings.NewReplacer("ß", "ss", "ﬀ", "ff", "ﬁ", "fi", "ﬂ", "fl", "ﬃ", "ffi", "ﬄ", "ffl", "ﬅ", "st", "ﬆ", "st")

// foldName is a name as a disk that ignores case compares it. More than lower case: a Mac's also takes "ſ" for "s",
// and skips invisible characters, so ".vſcode" there is the host's .vscode.
func foldName(name string) string {
	plain := true
	for i := 0; i < len(name) && plain; i++ {
		plain = name[i] < 0x80
	}
	if plain {
		return strings.ToLower(name)
	}
	name = strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Cf, r) {
			return -1
		}
		return unicode.ToLower(unicode.ToUpper(r))
	}, name)
	return accents(ligatures.Replace(name))
}

// accents makes the two ways to write an accented letter one: a Mac's disk takes "é" and "e" with a combining accent
// for the same name. Without Go's normalization tables (not in the standard library), both become one stand-in for "a
// letter with an accent", so "é" and "è" are equal too: in a denylist that's the safe side.
func accents(name string) string {
	const accented = '\ufffd'
	out := make([]rune, 0, len(name))
	for _, r := range name {
		switch {
		case (r >= 0x300 && r <= 0x36f || r == 0x3099 || r == 0x309a) && len(out) > 0: // a combining accent
			out[len(out)-1] = accented
		case r > 0x7f && (unicode.Is(unicode.Latin, r) || r >= 0x1f00 && r <= 0x1fff || strings.ContainsRune(composed, r)):
			out = append(out, accented)
		case r >= 0xac00 && r <= 0xd7a3: // a Korean syllable: the parts it's made of
			at := r - 0xac00
			out = append(out, 0x1100+at/588, 0x1161+at%588/28)
			if at%28 > 0 {
				out = append(out, 0x11a7+at%28)
			}
		default:
			out = append(out, r)
		}
	}
	return string(out)
}

// composed are the Greek, Cyrillic and Japanese letters (lower case) that can also be written as a letter and an accent.
const composed = "άέήίόύώϊϋΐΰ" + "йёїўѐѝѓќӂӑӓӗӛӝӟӣӥӧӫӭӯӱӳӵӹ" +
	"がぎぐげござじずぜぞだぢづでどばびぶべぼぱぴぷぺぽゔゞガギグゲゴザジズゼゾダヂヅデドバビブベボパピプペポヴヷヸヹヺヾ"
