package live

import "os/exec"

// Write answers one prompt about text with a backend's OneShot: commit messages and PR descriptions. kind picks
// the backend; "" means the first installed one that can, Default first. (true, the reply) or (false, why not).
func Write(kind, prompt, text string) (bool, string) {
	if kind != "" {
		k, ok := Lookup(kind)
		if !ok || k.OneShot == nil {
			return false, "No agent called " + kind + " can write this."
		}
		if _, err := exec.LookPath(k.Bin); err != nil {
			return false, k.Label + " isn't installed: " + k.Install
		}
		return k.OneShot(prompt, text)
	}
	for _, name := range append([]string{Default}, Names()...) {
		k, ok := Lookup(name)
		if !ok || k.OneShot == nil {
			continue
		}
		if _, err := exec.LookPath(k.Bin); err == nil {
			return k.OneShot(prompt, text)
		}
	}
	return false, "No agent CLI is installed to write this."
}

// Review answers one prompt about untrusted text with a backend's Review (see Kind.Review): multiplayer's Auto
// approval. kind picks the backend; "" means the first installed one that can, Default first.
func Review(kind, prompt, text string) (bool, string) {
	if kind != "" {
		k, ok := Lookup(kind)
		if !ok || k.Review == nil {
			return false, "No agent called " + kind + " can review without tools."
		}
		if _, err := exec.LookPath(k.Bin); err != nil {
			return false, k.Label + " isn't installed: " + k.Install
		}
		return k.Review(prompt, text)
	}
	if k, ok := reviewer(); ok {
		return k.Review(prompt, text)
	}
	return false, "No installed agent can review without tools (Claude Code can)."
}

// CanReview: an installed agent can Review.
func CanReview() bool {
	_, ok := reviewer()
	return ok
}

func reviewer() (Kind, bool) {
	for _, name := range append([]string{Default}, Names()...) {
		if k, ok := Lookup(name); ok && k.Review != nil {
			if _, err := exec.LookPath(k.Bin); err == nil {
				return k, true
			}
		}
	}
	return Kind{}, false
}
