// SPDX-License-Identifier: MIT

package engine

// JSON engine document storage primitives (docs/encoding.md §7.3/§7.4):
// chunk page layout, DocRef packing and document chunk splitting. The page
// chain allocator/wiring lands with the storage slice; these helpers are pure
// so the byte format can be tested in isolation.

import "fmt"

const (
	// jsonChunkPageType is PageType 7 (DocChunk), reserved for JSON docs.
	jsonChunkPageType PageType = 7
	// chunk header: docID u64 + chunkOffset u32 + usedLen u32 + next u64.
	jsonChunkHeaderSize = 8 + 4 + 4 + 8
	// chunk payload capacity inside one 8KB page.
	jsonChunkCapacity = pageSize - pageHeaderSize - jsonChunkHeaderSize
	// maxJSONDocChunks caps a document at 16MB.
	maxJSONDocChunks = maxJSONDocumentBytes / jsonChunkCapacity
)

// jsonDocRef is the B+ tree payload for one document. It is encoded as three
// u64 values so it fits the existing leaf entry format.
type jsonDocRef struct {
	chunkRoot uint64
	version   uint64
	totalLen  uint32
	crc       uint32
}

func (r jsonDocRef) encode() []uint64 {
	return []uint64{r.chunkRoot, r.version, uint64(r.totalLen)<<32 | uint64(r.crc)}
}

func decodeJSONDocRef(vals []uint64) (jsonDocRef, error) {
	if len(vals) != 3 {
		return jsonDocRef{}, fmt.Errorf("invalid JSON DocRef: %d values", len(vals))
	}
	packed := vals[2]
	return jsonDocRef{
		chunkRoot: vals[0],
		version:   vals[1],
		totalLen:  uint32(packed >> 32),
		crc:       uint32(packed),
	}, nil
}

// splitJSONDoc chunks a document payload. The caller checks the 16MB limit
// before calling; chunkCount > maxJSONDocChunks is rejected here as well.
func splitJSONDoc(payload []byte) ([][]byte, error) {
	if len(payload) > maxJSONDocumentBytes {
		return nil, fmt.Errorf("JSON document too large: %d bytes (max %d)", len(payload), maxJSONDocumentBytes)
	}
	count := (len(payload) + jsonChunkCapacity - 1) / jsonChunkCapacity
	if count == 0 {
		count = 1
	}
	if count > maxJSONDocChunks {
		return nil, fmt.Errorf("JSON document needs %d chunks (max %d)", count, maxJSONDocChunks)
	}
	chunks := make([][]byte, 0, count)
	for off := 0; off < len(payload); off += jsonChunkCapacity {
		end := off + jsonChunkCapacity
		if end > len(payload) {
			end = len(payload)
		}
		chunks = append(chunks, payload[off:end])
	}
	if len(chunks) == 0 {
		chunks = append(chunks, nil)
	}
	return chunks, nil
}

// writeJSONChunk fills one chunk page.
func writeJSONChunk(p Page, docID uint64, chunkOffset uint32, data []byte, next uint64) error {
	if len(data) > jsonChunkCapacity {
		return fmt.Errorf("JSON chunk too large: %d bytes (max %d)", len(data), jsonChunkCapacity)
	}
	h := p.header()
	h.PageType = jsonChunkPageType
	h.HeaderVersion = 1
	h.PayloadSize = uint32(jsonChunkHeaderSize + len(data))
	p.setHeader(h)
	putU64(p, pageHeaderSize, docID)
	putU32(p, pageHeaderSize+8, chunkOffset)
	putU32(p, pageHeaderSize+12, uint32(len(data)))
	putU64(p, pageHeaderSize+16, next)
	copy(p[pageHeaderSize+jsonChunkHeaderSize:], data)
	for i := pageHeaderSize + jsonChunkHeaderSize + len(data); i < len(p); i++ {
		p[i] = 0
	}
	return nil
}

// readJSONChunk decodes one chunk page.
func readJSONChunk(p Page) (docID uint64, chunkOffset uint32, data []byte, next uint64, err error) {
	h := p.header()
	if h.PageType != jsonChunkPageType {
		return 0, 0, nil, 0, fmt.Errorf("page is not a JSON chunk (type %d)", h.PageType)
	}
	docID = getU64(p, pageHeaderSize)
	chunkOffset = getU32(p, pageHeaderSize+8)
	used := int(getU32(p, pageHeaderSize+12))
	next = getU64(p, pageHeaderSize+16)
	if used < 0 || used > jsonChunkCapacity {
		return 0, 0, nil, 0, fmt.Errorf("invalid JSON chunk length %d", used)
	}
	start := pageHeaderSize + jsonChunkHeaderSize
	return docID, chunkOffset, p[start : start+used], next, nil
}
