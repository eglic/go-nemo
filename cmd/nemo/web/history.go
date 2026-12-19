// SPDX-License-Identifier: MIT

package web

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	historyFileName = "history.json"
	historyVersion  = 1
	maxPinned       = 10
	maxRecent       = 100
)

type HistoryEntry struct {
	ID     string `json:"id"`
	TM     string `json:"tm"`
	Top    bool   `json:"top,omitempty"`
	N      int    `json:"n"`
	Schema string `json:"schema"`
	SQL    string `json:"sql"`
}

// historyFile is the on-disk document. It is plain UTF-8 JSON so the Web
// console keeps no XML dependency.
type historyFile struct {
	Version int            `json:"version"`
	Entries []HistoryEntry `json:"entries"`
}

type History struct {
	mu   sync.Mutex
	path string
	list []HistoryEntry
	next int
}

func newHistory(dir string) (*History, error) {
	h := &History{path: filepath.Join(dir, historyFileName)}
	b, err := os.ReadFile(h.path)
	if os.IsNotExist(err) {
		return h, nil
	}
	if err != nil {
		return nil, err
	}
	if len(b) == 0 {
		return h, nil
	}
	var doc historyFile
	if err := json.Unmarshal(b, &doc); err != nil {
		return nil, fmt.Errorf("read %s: %w", historyFileName, err)
	}
	for _, e := range doc.Entries {
		if e.N <= 0 {
			e.N = 1
		}
		if e.ID == "" {
			h.next++
			e.ID = strconv.Itoa(h.next)
		} else if id, err := strconv.Atoi(e.ID); err == nil && id > h.next {
			h.next = id
		}
		h.list = append(h.list, e)
	}
	h.normalize()
	return h, nil
}

func (h *History) normalize() {
	sort.SliceStable(h.list, func(i, j int) bool {
		a, b := h.list[i], h.list[j]
		if a.Top != b.Top {
			return a.Top
		}
		if a.N != b.N {
			return a.N > b.N
		}
		if a.TM != b.TM {
			return a.TM > b.TM
		}
		return a.ID < b.ID
	})
	pinned := 0
	for _, e := range h.list {
		if e.Top {
			pinned++
		}
	}
	if pinned > maxPinned {
		seen := 0
		for i := range h.list {
			if h.list[i].Top {
				seen++
				if seen > maxPinned {
					h.list[i].Top = false
				}
			}
		}
	}
	for {
		recent := 0
		for _, e := range h.list {
			if !e.Top {
				recent++
			}
		}
		if recent <= maxRecent {
			break
		}
		worst := -1
		for i, e := range h.list {
			if e.Top {
				continue
			}
			if worst < 0 || e.N < h.list[worst].N || (e.N == h.list[worst].N && e.TM < h.list[worst].TM) {
				worst = i
			}
		}
		h.list = append(h.list[:worst], h.list[worst+1:]...)
	}
	sort.SliceStable(h.list, func(i, j int) bool {
		a, b := h.list[i], h.list[j]
		if a.Top != b.Top {
			return a.Top
		}
		if a.N != b.N {
			return a.N > b.N
		}
		return a.TM > b.TM
	})
}

func (h *History) List() []HistoryEntry {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]HistoryEntry, len(h.list))
	copy(out, h.list)
	return out
}

func (h *History) Record(sqlText, schema string) error {
	sqlText = strings.TrimSpace(sqlText)
	if sqlText == "" {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	now := time.Now().Format("2006-01-02 15:04:05")
	found := -1
	for i := range h.list {
		if h.list[i].SQL == sqlText && h.list[i].Schema == schema {
			found = i
			break
		}
	}
	if found >= 0 {
		h.list[found].N++
		h.list[found].TM = now
	} else {
		h.next++
		h.list = append(h.list, HistoryEntry{ID: strconv.Itoa(h.next), TM: now, N: 1, Schema: schema, SQL: sqlText})
	}
	h.normalize()
	return h.saveLocked()
}

func (h *History) Pin(id string, top bool) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	for i := range h.list {
		if h.list[i].ID != id {
			continue
		}
		if top && !h.list[i].Top {
			pinned := 0
			for _, e := range h.list {
				if e.Top {
					pinned++
				}
			}
			if pinned >= maxPinned {
				return fmt.Errorf("最多置顶 %d 条", maxPinned)
			}
		}
		h.list[i].Top = top
		h.normalize()
		return h.saveLocked()
	}
	return fmt.Errorf("history entry %q not found", id)
}

func (h *History) Delete(id string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	for i := range h.list {
		if h.list[i].ID != id {
			continue
		}
		if h.list[i].Top {
			return fmt.Errorf("置顶记录需要先取消置顶")
		}
		h.list = append(h.list[:i], h.list[i+1:]...)
		return h.saveLocked()
	}
	return fmt.Errorf("history entry %q not found", id)
}

func (h *History) saveLocked() error {
	b, err := json.MarshalIndent(historyFile{Version: historyVersion, Entries: h.list}, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	tmp := h.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, h.path)
}

// ShortSQL is the one-line preview shown in the notebook/template.
func (e HistoryEntry) ShortSQL() string {
	s := strings.Join(strings.Fields(e.SQL), " ")
	r := []rune(s)
	if len(r) > 80 {
		return string(r[:79]) + "…"
	}
	return s
}
