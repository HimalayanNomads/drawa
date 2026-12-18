package share

import (
	"path"
	"sort"
	"strings"
)

// Match reports whether a slash-separated path relative to the root matches pattern, with gitignore-like rules:
//   - a pattern with no slash but a trailing one (".env*", "*.pem", "secrets/") matches any path with a segment
//     matching it, at any depth, and so everything inside that segment;
//   - any other pattern is anchored at the root ("src/**", "web/*.ts"); "**" stands for any number of segments,
//     and a trailing "/" or "/**" means everything inside;
//   - "*", "?" and "[...]" work within one segment, as path.Match.
//
// fold matches case-insensitively, which deny patterns use: on a case-insensitive disk ".ENV" is the same file.
func Match(pattern, rel string, fold bool) bool {
	if fold {
		pattern, rel = strings.ToLower(pattern), strings.ToLower(rel)
	}
	if rel == "" || rel == "." {
		return pattern == "**" || pattern == "**/"
	}
	parts := strings.Split(rel, "/")
	trimmed := strings.TrimSuffix(pattern, "/")
	if !strings.Contains(trimmed, "/") && trimmed != "**" {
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

// matchSegments matches pattern segments against path segments; "**" takes zero or more.
func matchSegments(want, parts []string) bool {
	for len(want) > 0 {
		if want[0] == "**" {
			for skip := 0; skip <= len(parts); skip++ {
				if matchSegments(want[1:], parts[skip:]) {
					return true
				}
			}
			return false
		}
		if len(parts) == 0 {
			return false
		}
		if ok, _ := path.Match(want[0], parts[0]); !ok {
			return false
		}
		want, parts = want[1:], parts[1:]
	}
	return len(parts) == 0
}

func matchAny(patterns []string, rel string, fold bool) bool {
	for _, pattern := range patterns {
		if Match(pattern, rel, fold) {
			return true
		}
	}
	return false
}

func sortStrings(list []string) { sort.Strings(list) }
