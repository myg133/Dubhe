package callback

import (
	"agentos/core/hub"
	"agentos/core/store"
)

const deadLetterWindowMs int64 = 600000
const deadLetterThreshold = 3

func degradeSubTx(sub *persistedSub, reason string, nowMs int64, queueDepth int) map[string]any {
	prev := sub.State
	sub.State = hub.CallbackStateDegraded
	sub.LastErrorClass = reason
	sub.StateBeforeChallenge = ""
	sub.UpdatedAtMs = nowMs
	return map[string]any{
		"callback_id": sub.CallbackID, "previous_state": prev, "state": sub.State,
		"reason": reason, "dead_letter_count": sub.DeadLetterCount, "queue_depth": queueDepth,
	}
}

func recordDeadLetterWindow(sub *persistedSub, nowMs int64) {
	cut := nowMs - deadLetterWindowMs
	kept := sub.DeadLetterTimesMs[:0]
	for _, t := range sub.DeadLetterTimesMs {
		if t > cut {
			kept = append(kept, t)
		}
	}
	sub.DeadLetterTimesMs = append(kept, nowMs)
	sub.DeadLetterCount++
}

func deadLetterThresholdHit(sub *persistedSub, nowMs int64) bool {
	cut := nowMs - deadLetterWindowMs
	n := 0
	for _, t := range sub.DeadLetterTimesMs {
		if t > cut {
			n++
		}
	}
	return n >= deadLetterThreshold
}

func advanceWatermarkTx(tx *store.Tx, sub *persistedSub) error {
	items, err := listItemsTx(tx, sub.CallbackID)
	if err != nil {
		return err
	}
	next := sub.DeliveredSeq + 1
	for {
		it := findItemSeq(items, next)
		if it == nil {
			break
		}
		if it.State != itemStateDelivered && it.State != itemStateDeadLetter {
			break
		}
		sub.DeliveredSeq = next
		next++
	}
	return nil
}

func findItemSeq(items []*persistedItem, seq int64) *persistedItem {
	for _, it := range items {
		if it.Seq == seq {
			return it
		}
	}
	return nil
}

func oldestEvictableEvent(items []*persistedItem, nowMs int64) *persistedItem {
	for _, it := range items {
		if it.NotificationType != hub.CallbackTypeEvent {
			continue
		}
		if !nonTerminalItem(it) || it.State == itemStateInFlight {
			continue
		}
		if it.ExpiresAtMs > 0 && it.ExpiresAtMs <= nowMs {
			continue
		}
		return it
	}
	return nil
}
