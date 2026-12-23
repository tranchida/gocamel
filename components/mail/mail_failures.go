package mail

import (
	"cmp"
	"slices"
)

// failureLog remembers the messages that could not be processed. They stay in
// the mailbox and are listed again by every poll: with a fetchSize, enough of
// them at the head of the mailbox would keep the consumer from ever reaching
// the other messages. It is used by the polling goroutine only.
type failureLog[K comparable] struct {
	sequence int
	last     map[K]int // rank of the last failure
}

// record notes the outcome of processing the message id.
func (l *failureLog[K]) record(id K, err error) {
	if err == nil {
		delete(l.last, id)
		return
	}
	if l.last == nil {
		l.last = make(map[K]int)
	}
	l.sequence++
	l.last[id] = l.sequence
}

// order returns ids with the messages that have failed moved to the end, the
// oldest failure first. Messages that are no longer listed are forgotten.
func (l *failureLog[K]) order(ids []K) []K {
	if len(l.last) == 0 {
		return ids
	}
	listed := make(map[K]int, len(l.last))
	for _, id := range ids {
		if rank, ok := l.last[id]; ok {
			listed[id] = rank
		}
	}
	l.last = listed
	ids = slices.Clone(ids)
	slices.SortStableFunc(ids, func(a, b K) int { return cmp.Compare(listed[a], listed[b]) })
	return ids
}
