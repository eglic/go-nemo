// SPDX-License-Identifier: MIT

package web

import (
	"encoding/xml"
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
	historyFileName = "history.xml"
	maxPinned       = 10
	maxRecent       = 100
)

type HistoryEntry struct {
	ID     string
	TM     string
	Top    bool
	N      int
	Schema string
	SQL    string
}

func (e HistoryEntry) ShortSQL() string {
	s := strings.TrimSpace(strings.ReplaceAll(e.SQL, "\n", " "))
	if len([]rune(s)) > 120 {
		return string([]rune(s)[:120]) + "..."
	}
	return s
}

func (e HistoryEntry) QueryEscape() string {
	return strings.ReplaceAll(urlQueryEscape(e.SQL), "+", "%20")
}

type historyXML struct {
	XMLName xml.Name      `xml:"Notebook"`
	Entries []historyNode `xml:"Query"`
}

type historyNode struct {
	ID     string `xml:"ID,attr,omitempty"`
	TM     string `xml:"TM,attr,omitempty"`
	TOP    string `xml:"TOP,attr,omitempty"`
	N      string `xml:"N,attr,omitempty"`
	Schema string `xml:"SCHEMA,attr,omitempty"`
	SQL    string `xml:",chardata"`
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
	var doc historyXML
	if err := xml.Unmarshal(b, &doc); err != nil {
		return nil, fmt.Errorf("read %s: %w", historyFileName, err)
	}
	for _, n := range doc.Entries {
		e := HistoryEntry{ID: n.ID, TM: n.TM, Top: n.TOP == "1" || strings.EqualFold(n.TOP, "true"), Schema: n.Schema, SQL: n.SQL}
		e.N, _ = strconv.Atoi(n.N)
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
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="utf-8"?>`)
	b.WriteString("\n<Notebook>\n")
	for _, e := range h.list {
		b.WriteString(` <Query ID="`)
		b.WriteString(xmlAttr(e.ID))
		b.WriteString(`" TM="`)
		b.WriteString(xmlAttr(e.TM))
		b.WriteString(`"`)
		if e.Top {
			b.WriteString(` TOP="1"`)
		}
		b.WriteString(` N="`)
		b.WriteString(strconv.Itoa(e.N))
		b.WriteString(`" SCHEMA="`)
		b.WriteString(xmlAttr(e.Schema))
		b.WriteString(`"><![CDATA[`)
		b.WriteString(escapeCDATA(e.SQL))
		b.WriteString(`]]></Query>`)
		b.WriteByte('\n')
	}
	b.WriteString("</Notebook>\n")
	tmp := h.path + ".tmp"
	if err := os.WriteFile(tmp, []byte(b.String()), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, h.path)
}

func xmlAttr(s string) string {
	r := strings.NewReplacer("&", "&amp;", `"`, "&quot;", "<", "&lt;", ">", "&gt;")
	return r.Replace(s)
}

func escapeCDATA(s string) string {
	return strings.ReplaceAll(s, "]]>", "]]]]><![CDATA[>")
}
