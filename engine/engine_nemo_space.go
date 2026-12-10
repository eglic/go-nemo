// SPDX-License-Identifier: MIT

package engine

// defaultNemoSpaceID is the placeholder page-image space ID used by the
// JSON/FIFO engines until Phase 4 gives each space file its own ID.
const defaultNemoSpaceID uint64 = 1

// NemoSpace is the physical NEMO tablespace handle. Phase 2 extracts the
// PagedFile out of DB so later phases can hold one handle per space. The DB
// still owns a single default NemoSpace for now.

type nemoSpace struct {
	id       uint64
	name     string
	file     string
	pageSize int
	pf       *PagedFile
}
