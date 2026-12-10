// SPDX-License-Identifier: MIT

package engine

// FIFO claim/ack/fail state machine. Ready rows live in the seq tree; CLAIM
// moves them to the inflight tree keyed by msgID with a lease token; ACK drops
// them; FAIL/timed-out claims requeue at the tail (retry++) or move to the
// long-term failed tree.

import (
	"strings"
	"time"
)

type fifoClaimed struct {
	Seq        uint64
	MsgID      uint64
	Token      uint64
	LeaseUntil int64
	Vals       []Value
}

type fifoFailedRow struct {
	MsgID    uint64
	Retry    uint64
	FailedAt int64
	Vals     []Value
}

// sweepExpiredLocked requeues/fails inflight messages whose lease expired.
// Caller holds the write group (inside commit).
func (f *fifoEngine) sweepExpiredLocked(q *fifoQueue, now int64) error {
	var expired []struct {
		msgID uint64
		v     fifoInflight
	}
	if err := f.forEachInflight(q, func(msgID uint64, v fifoInflight) error {
		if now >= v.leaseUntil {
			expired = append(expired, struct {
				msgID uint64
				v     fifoInflight
			}{msgID, v})
		}
		return nil
	}); err != nil {
		return err
	}
	for _, e := range expired {
		if err := f.failLocked(q, e.msgID, e.v, q.FailAction, now); err != nil {
			return err
		}
	}
	return nil
}

// failLocked applies the failure policy to one inflight message.
func (f *fifoEngine) failLocked(q *fifoQueue, msgID uint64, v fifoInflight, action uint8, now int64) error {
	root, err := f.pf.btreeRemove(q.InflightRoot, jsonDocKey(msgID), nil)
	if err != nil {
		return err
	}
	q.InflightRoot = root
	q.InflightCount--
	switch action {
	case 3: // explicit REQUEUE: force requeue regardless of retry budget
		seq := q.NextSeq
		if seq == 0 {
			seq = 1
		}
		rroot, err := f.pf.btreePutRaw(q.Root, jsonDocKey(seq), encodeFIFOReady(v.ref, v.retry+1, msgID), true)
		if err != nil {
			return err
		}
		q.Root = rroot
		q.NextSeq = seq + 1
		q.Count++
	case 1: // DROP
		_ = f.pf.freeJSONDoc(v.ref.chunkRoot)
	case 2: // FAILED
		failedAt := now
		froot, err := f.pf.btreePutRaw(q.FailedRoot, jsonDocKey(msgID), encodeFIFOFailed(fifoFailed{ref: v.ref, retry: v.retry, failedAt: failedAt}), true)
		if err != nil {
			return err
		}
		q.FailedRoot = froot
		q.FailedCount++
	default: // REQUEUE
		if v.retry >= uint64(q.Retry) {
			froot, err := f.pf.btreePutRaw(q.FailedRoot, jsonDocKey(msgID), encodeFIFOFailed(fifoFailed{ref: v.ref, retry: v.retry, failedAt: now}), true)
			if err != nil {
				return err
			}
			q.FailedRoot = froot
			q.FailedCount++
			return nil
		}
		seq := q.NextSeq
		if seq == 0 {
			seq = 1
		}
		rroot, err := f.pf.btreePutRaw(q.Root, jsonDocKey(seq), encodeFIFOReady(v.ref, v.retry+1, msgID), true)
		if err != nil {
			return err
		}
		q.Root = rroot
		q.NextSeq = seq + 1
		q.Count++
	}
	return nil
}

// Claim moves up to limit visible ready rows to inflight and returns leases.
func (f *fifoEngine) Claim(name string, limit int, timeoutSeconds int) ([]fifoClaimed, error) {
	var out []fifoClaimed
	err := f.commit(func() error {
		q, ok := f.queues[strings.ToLower(name)]
		if !ok {
			return wrapError(ErrorNotFound, ErrNotFound, "FIFO queue %q does not exist", name)
		}
		if limit <= 0 {
			limit = 1
		}
		lease := int(q.LeaseSeconds)
		if timeoutSeconds > 0 {
			lease = timeoutSeconds
		}
		now := time.Now()
		if err := f.sweepExpiredLocked(q, now.UnixNano()); err != nil {
			return err
		}
		type victim struct {
			seq   uint64
			msgID uint64
			ref   jsonDocRef
			retry uint64
			row   []Value
		}
		var picked []victim
		if err := f.forEachReady(q, func(seq uint64, ref jsonDocRef, retry, msgID uint64) error {
			if len(picked) >= limit {
				return errStopIteration
			}
			payload, err := f.pf.readJSONDoc(msgID, ref)
			if err != nil {
				return err
			}
			row, enqueuedAt, _, err := decodeFIFORow(payload, q.Columns)
			if err != nil {
				return err
			}
			if now.UnixNano() < enqueuedAt+int64(q.DelaySeconds)*int64(time.Second) {
				return errStopIteration
			}
			picked = append(picked, victim{seq: seq, msgID: msgID, ref: ref, retry: retry, row: row})
			return nil
		}); err != nil {
			return err
		}
		for _, v := range picked {
			token := q.NextClaimToken
			if token == 0 {
				token = 1
			}
			q.NextClaimToken = token + 1
			leaseUntil := now.Add(time.Duration(lease) * time.Second).UnixNano()
			root, err := f.pf.btreeRemove(q.Root, jsonDocKey(v.seq), nil)
			if err != nil {
				return err
			}
			q.Root = root
			q.Count--
			iroot, err := f.pf.btreePutRaw(q.InflightRoot, jsonDocKey(v.msgID), encodeFIFOInflight(fifoInflight{ref: v.ref, token: token, leaseUntil: leaseUntil, retry: v.retry}), true)
			if err != nil {
				return err
			}
			q.InflightRoot = iroot
			q.InflightCount++
			out = append(out, fifoClaimed{Seq: v.seq, MsgID: v.msgID, Token: token, LeaseUntil: leaseUntil, Vals: v.row})
		}
		return f.persistCatalog()
	})
	return out, err
}

// Ack removes one inflight message after verifying the claim token.
func (f *fifoEngine) Ack(name string, msgID, token uint64) error {
	return f.commit(func() error {
		q, ok := f.queues[strings.ToLower(name)]
		if !ok {
			return wrapError(ErrorNotFound, ErrNotFound, "FIFO queue %q does not exist", name)
		}
		vals, err := f.pf.btreeLookup(q.InflightRoot, jsonDocKey(msgID))
		if err != nil {
			return err
		}
		if len(vals) != 6 {
			return wrapError(ErrorNotFound, ErrNotFound, "FIFO message %d is not inflight", msgID)
		}
		v, err := decodeFIFOInflight(vals)
		if err != nil {
			return err
		}
		if v.token != token {
			return wrapError(ErrorInvalid, ErrInvalid, "invalid FIFO claim token for message %d", msgID)
		}
		if time.Now().UnixNano() >= v.leaseUntil {
			return wrapError(ErrorInvalid, ErrInvalid, "FIFO claim for message %d has expired", msgID)
		}
		root, err := f.pf.btreeRemove(q.InflightRoot, jsonDocKey(msgID), nil)
		if err != nil {
			return err
		}
		q.InflightRoot = root
		q.InflightCount--
		_ = f.pf.freeJSONDoc(v.ref.chunkRoot)
		return f.persistCatalog()
	})
}

// Fail marks one inflight message failed; action 0 uses the queue policy.
func (f *fifoEngine) Fail(name string, msgID, token uint64, action uint8) error {
	return f.commit(func() error {
		q, ok := f.queues[strings.ToLower(name)]
		if !ok {
			return wrapError(ErrorNotFound, ErrNotFound, "FIFO queue %q does not exist", name)
		}
		vals, err := f.pf.btreeLookup(q.InflightRoot, jsonDocKey(msgID))
		if err != nil {
			return err
		}
		if len(vals) != 6 {
			return wrapError(ErrorNotFound, ErrNotFound, "FIFO message %d is not inflight", msgID)
		}
		v, err := decodeFIFOInflight(vals)
		if err != nil {
			return err
		}
		if v.token != token {
			return wrapError(ErrorInvalid, ErrInvalid, "invalid FIFO claim token for message %d", msgID)
		}
		if action > 3 {
			action = q.FailAction
		}
		if err := f.failLocked(q, msgID, v, action, time.Now().UnixNano()); err != nil {
			return err
		}
		return f.persistCatalog()
	})
}

// FailedRows lists the long-term failed view.
func (f *fifoEngine) FailedRows(name string, limit int) ([]fifoFailedRow, error) {
	f.readMu.RLock()
	defer f.readMu.RUnlock()
	q, ok := f.queues[strings.ToLower(name)]
	if !ok {
		return nil, wrapError(ErrorNotFound, ErrNotFound, "FIFO queue %q does not exist", name)
	}
	var out []fifoFailedRow
	err := f.forEachFailed(q, func(msgID uint64, v fifoFailed) error {
		if limit > 0 && len(out) >= limit {
			return errStopIteration
		}
		payload, err := f.pf.readJSONDoc(msgID, v.ref)
		if err != nil {
			return err
		}
		row, _, _, err := decodeFIFORow(payload, q.Columns)
		if err != nil {
			return err
		}
		out = append(out, fifoFailedRow{MsgID: msgID, Retry: v.retry, FailedAt: v.failedAt, Vals: row})
		return nil
	})
	return out, err
}

// DropFailed deletes one failed message permanently.
func (f *fifoEngine) DropFailed(name string, msgID uint64) error {
	return f.commit(func() error {
		q, ok := f.queues[strings.ToLower(name)]
		if !ok {
			return wrapError(ErrorNotFound, ErrNotFound, "FIFO queue %q does not exist", name)
		}
		vals, err := f.pf.btreeLookup(q.FailedRoot, jsonDocKey(msgID))
		if err != nil {
			return err
		}
		if len(vals) != 5 {
			return wrapError(ErrorNotFound, ErrNotFound, "FIFO failed message %d not found", msgID)
		}
		v, err := decodeFIFOFailed(vals)
		if err != nil {
			return err
		}
		root, err := f.pf.btreeRemove(q.FailedRoot, jsonDocKey(msgID), nil)
		if err != nil {
			return err
		}
		q.FailedRoot = root
		q.FailedCount--
		_ = f.pf.freeJSONDoc(v.ref.chunkRoot)
		return f.persistCatalog()
	})
}

// RetryFailed moves one failed message back to the ready tail with retry reset.
func (f *fifoEngine) RetryFailed(name string, msgID uint64) error {
	return f.commit(func() error {
		q, ok := f.queues[strings.ToLower(name)]
		if !ok {
			return wrapError(ErrorNotFound, ErrNotFound, "FIFO queue %q does not exist", name)
		}
		vals, err := f.pf.btreeLookup(q.FailedRoot, jsonDocKey(msgID))
		if err != nil {
			return err
		}
		if len(vals) != 5 {
			return wrapError(ErrorNotFound, ErrNotFound, "FIFO failed message %d not found", msgID)
		}
		v, err := decodeFIFOFailed(vals)
		if err != nil {
			return err
		}
		froot, err := f.pf.btreeRemove(q.FailedRoot, jsonDocKey(msgID), nil)
		if err != nil {
			return err
		}
		q.FailedRoot = froot
		q.FailedCount--
		seq := q.NextSeq
		if seq == 0 {
			seq = 1
		}
		rroot, err := f.pf.btreePutRaw(q.Root, jsonDocKey(seq), encodeFIFOReady(v.ref, 0, msgID), true)
		if err != nil {
			return err
		}
		q.Root = rroot
		q.NextSeq = seq + 1
		q.Count++
		return f.persistCatalog()
	})
}
