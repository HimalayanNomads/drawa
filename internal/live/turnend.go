package live

// turnEnded is told when a card's agent stops working: a result came with no queued message left to read, or its
// process ended. internal/checkpoint takes the snapshot that closes the turn's file changes from it.
var turnEnded []func(cid string)

// OnTurnEnd runs fn(cid) after each turn of a card ends. It runs on the card's output reader, so fn must return at
// once (start a goroutine for anything slow). Register from an init() or before cards start: the list isn't locked.
func OnTurnEnd(fn func(cid string)) { turnEnded = append(turnEnded, fn) }

// endTurn tells the OnTurnEnd listeners (not for Meta's private instance, which has no card).
func (l *Live) endTurn() {
	if l.cid == "" {
		return
	}
	for _, fn := range turnEnded {
		fn(l.cid)
	}
}
