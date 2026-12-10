// SPDX-License-Identifier: MIT

package engine

import "fmt"

// FIFO rows are encoded with the shared state value codec (type tag + payload),
// prefixed by the column count so a different queue layout is rejected early.
func encodeFIFORow(row []Value) ([]byte, error) {
	w := &binWriter{}
	w.u32(uint32(len(row)))
	for _, v := range row {
		if err := w.value(v); err != nil {
			return nil, err
		}
	}
	return w.b, nil
}

func decodeFIFORow(data []byte, cols []fifoColumn) ([]Value, error) {
	r := &binReader{b: data}
	n := int(r.u32())
	if err := r.need(0); err != nil {
		return nil, err
	}
	if n != len(cols) {
		return nil, fmt.Errorf("FIFO row has %d values, want %d", n, len(cols))
	}
	row := make([]Value, n)
	for i := 0; i < n; i++ {
		v, err := r.value()
		if err != nil {
			return nil, err
		}
		row[i] = v
	}
	if r.off != len(data) {
		return nil, fmt.Errorf("FIFO row has trailing bytes")
	}
	return row, nil
}
