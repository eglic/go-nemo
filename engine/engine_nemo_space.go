// SPDX-License-Identifier: MIT

package engine

import "git.ziima.cn/eglic/nss-core/consts"

// defaultNemoSpaceID is the placeholder page-image space ID used by the
// JSON/FIFO engines until Phase 4 gives each space file its own ID.
const defaultNemoSpaceID uint64 = consts.NEMO_DEFAULT_SPACE_ID

// spaceImageID is the space tag written into page images. Standalone engine
// tests open engines without a registry, so they keep the single-space
// placeholder until the DB injects the master id.
func (j *jsonEngine) spaceImageID() uint64 {
	if j.spaceID != 0 {
		return j.spaceID
	}
	return defaultNemoSpaceID
}

// spaceImageID is the FIFO analogue of (*jsonEngine).spaceImageID.
func (f *fifoEngine) spaceImageID() uint64 {
	if f.spaceID != 0 {
		return f.spaceID
	}
	return defaultNemoSpaceID
}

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
