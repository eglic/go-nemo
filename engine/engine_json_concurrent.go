// SPDX-License-Identifier: MIT

package engine

// Deferred page reclamation for concurrent readers. A reader that fetched a
// DocRef may still be reading its chunk pages when a writer replaces/deletes the
// document. Writers therefore move the old chunk roots / tree pages to a retire
// list; the list is only released at the start of a later write when no reader
// is active. Readers increment activeReaders before their tree lookup, so a
// writer can never free pages a reader could still reach.

func (j *jsonEngine) beginRead() {
	j.retireMu.Lock()
	j.activeReaders++
	j.retireMu.Unlock()
}

func (j *jsonEngine) endRead() {
	j.retireMu.Lock()
	j.activeReaders--
	j.retireMu.Unlock()
}

func (j *jsonEngine) deferFreeDoc(root uint64) {
	if !validPageID(root) {
		return
	}
	j.retireMu.Lock()
	j.retiredDocs = append(j.retiredDocs, root)
	j.retireMu.Unlock()
}

func (j *jsonEngine) deferFreeTree(root uint64) {
	if root == 0 {
		return
	}
	j.retireMu.Lock()
	j.retiredTrees = append(j.retiredTrees, root)
	j.retireMu.Unlock()
}

// tryFlushRetired releases deferred pages when no reader is active.
func (j *jsonEngine) tryFlushRetired() error {
	j.retireMu.Lock()
	if j.activeReaders > 0 {
		j.retireMu.Unlock()
		return nil
	}
	docs := j.retiredDocs
	trees := j.retiredTrees
	j.retiredDocs = nil
	j.retiredTrees = nil
	j.retireMu.Unlock()
	for _, root := range docs {
		if err := j.pf.freeJSONDoc(root); err != nil {
			return err
		}
	}
	for _, root := range trees {
		j.pf.btreeReleaseTree(root)
	}
	return nil
}

// flushRetiredForce releases everything (Close: callers must have stopped reads).
func (j *jsonEngine) flushRetiredForce() {
	j.retireMu.Lock()
	docs := j.retiredDocs
	trees := j.retiredTrees
	j.retiredDocs = nil
	j.retiredTrees = nil
	j.retireMu.Unlock()
	for _, root := range docs {
		_ = j.pf.freeJSONDoc(root)
	}
	for _, root := range trees {
		j.pf.btreeReleaseTree(root)
	}
}
