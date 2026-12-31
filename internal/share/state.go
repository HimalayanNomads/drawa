package share

import (
	"cmp"
	"slices"
	"sort"
)

/* ---------- what the host's page shows ---------- */

// State is everything the host's Multiplayer panel shows.
func (h *Host) State() map[string]any {
	h.reloadConfig()
	cfg := h.guard.config()
	h.mu.Lock()
	defer h.mu.Unlock()
	guests := []Guest{}
	for _, id := range h.order {
		if guest := h.guests[id]; guest != nil {
			guests = append(guests, *guest)
		}
	}
	proposals := []Proposal{}
	for _, p := range h.proposals {
		one := p.public()
		one.Diff = "" // the page asks for the ones it shows (Proposal): this is read again on every change
		proposals = append(proposals, one)
	}
	slices.SortFunc(proposals, func(a, b Proposal) int { return cmp.Compare(b.n, a.n) }) // newest first; many can share a second
	commands := []string{}
	for name := range cfg.Commands {
		commands = append(commands, name)
	}
	sort.Strings(commands)
	tailnet := ""
	if h.tailnet != nil { // (h.mu is held: not TailnetAddr)
		tailnet = h.tailnet.addr
	}
	return map[string]any{
		"sharing": true, "name": h.Name, "guests": guests, "proposals": proposals, "active": h.active, "returning": h.returnTo,
		"roles": cfg.RoleNames(), "commands": commands, "checks": cfg.Checks, "sandbox": h.runner.Name(), "sandboxError": h.sandboxError(),
		"tailnet": tailnet, "configError": h.cfgError, "returned": h.returned, "reviewer": h.review != nil && (CanReview == nil || CanReview()),
	}
}

func (h *Host) sandboxError() string {
	none, _ := h.runner.(noRunner)
	return none.why
}
