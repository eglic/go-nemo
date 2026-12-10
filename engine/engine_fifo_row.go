// SPDX-License-Identifier: MIT

package engine

import "fmt"

// FIFO rows are encoded with the shared state value codec (type tag + payload),
// prefixed by the enqueue timestamp and column count so a different queue
// layout is rejected early.
func encodeFIFORow(row []Value, enqueuedAt int64, msgID uint64) ([]byte, error) {
	w := &binWriter{}
	w.i64(enqueuedAt)
	w.u64(msgID)
	w.u32(uint32(len(row)))
	for _, v := range row {
		if err := w.value(v); err != nil {
			return nil, err
		}
	}
	return w.b, nil
}

func decodeFIFORow(data []byte, cols []fifoColumn) ([]Value, int64, uint64, error) {
	r := &binReader{b: data}
	enqueuedAt := r.i64()
	msgID := r.u64()
	n := int(r.u32())
	if err := r.need(0); err != nil {
		return nil, 0, 0, err
	}
	if n != len(cols) {
		return nil, 0, 0, fmt.Errorf("FIFO row has %d values, want %d", n, len(cols))
	}
	row := make([]Value, n)
	for i := 0; i < n; i++ {
		v, err := r.value()
		if err != nil {
			return nil, 0, 0, err
		}
		row[i] = v
	}
	if r.off != len(data) {
		return nil, 0, 0, fmt.Errorf("FIFO row has trailing bytes")
	}
	return row, enqueuedAt, msgID, nil
}
