package live

// CardWorking reports whether handing this conversation off would overlap local agent work.
func CardWorking(cid string) bool {
	Mu.Lock()
	defer Mu.Unlock()
	if starting[cid] != nil {
		return true
	}
	card := Registry[cid]
	if card == nil {
		return false
	}
	card.mu.Lock()
	defer card.mu.Unlock()
	return !card.exited && (card.working() || card.inflight > 0 || len(card.calls) > 0 || len(card.unread) > 0)
}
