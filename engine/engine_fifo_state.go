// SPDX-License-Identifier: MIT

package engine

import "fmt"

// FIFO B+ tree value layouts. Ready: [ref3, retry, msgID]; inflight: [ref3,
// token, leaseUntil, retry]; failed: [ref3, retry, failedAt].

func encodeFIFOReady(ref jsonDocRef, retry, msgID uint64) []uint64 {
	v := ref.encode()
	return append(v, retry, msgID)
}

func decodeFIFOReady(vals []uint64) (jsonDocRef, uint64, uint64, error) {
	if len(vals) != 5 {
		return jsonDocRef{}, 0, 0, fmt.Errorf("invalid FIFO ready value")
	}
	ref, err := decodeJSONDocRef(vals[:3])
	if err != nil {
		return jsonDocRef{}, 0, 0, err
	}
	return ref, vals[3], vals[4], nil
}

type fifoInflight struct {
	ref        jsonDocRef
	token      uint64
	leaseUntil int64
	retry      uint64
}

func encodeFIFOInflight(v fifoInflight) []uint64 {
	out := v.ref.encode()
	out = append(out, v.token, uint64(v.leaseUntil), v.retry)
	return out
}

func decodeFIFOInflight(vals []uint64) (fifoInflight, error) {
	if len(vals) != 6 {
		return fifoInflight{}, fmt.Errorf("invalid FIFO inflight value")
	}
	ref, err := decodeJSONDocRef(vals[:3])
	if err != nil {
		return fifoInflight{}, err
	}
	return fifoInflight{ref: ref, token: vals[3], leaseUntil: int64(vals[4]), retry: vals[5]}, nil
}

type fifoFailed struct {
	ref      jsonDocRef
	retry    uint64
	failedAt int64
}

func encodeFIFOFailed(v fifoFailed) []uint64 {
	out := v.ref.encode()
	out = append(out, v.retry, uint64(v.failedAt))
	return out
}

func decodeFIFOFailed(vals []uint64) (fifoFailed, error) {
	if len(vals) != 5 {
		return fifoFailed{}, fmt.Errorf("invalid FIFO failed value")
	}
	ref, err := decodeJSONDocRef(vals[:3])
	if err != nil {
		return fifoFailed{}, err
	}
	return fifoFailed{ref: ref, retry: vals[3], failedAt: int64(vals[4])}, nil
}

func fifoFailActionName(a uint8) string {
	switch a {
	case 1:
		return "DROP"
	case 2:
		return "FAILED"
	default:
		return "REQUEUE"
	}
}

func parseFIFOFailAction(s string) (uint8, bool) {
	switch s {
	case "REQUEUE":
		return 0, true
	case "DROP":
		return 1, true
	case "FAILED":
		return 2, true
	}
	return 0, false
}
