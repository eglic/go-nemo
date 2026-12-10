// SPDX-License-Identifier: MIT

package engine

// NemoSpace is the physical NEMO tablespace handle. Phase 2 extracts the
// PagedFile out of DB so later phases can hold one handle per space. The DB
// still owns a single default NemoSpace for now.
const defaultNemoSpaceID uint64 = 1

type nemoSpace struct {
	id       uint64
	name     string
	file     string
	pageSize int
	pf       *PagedFile
}
