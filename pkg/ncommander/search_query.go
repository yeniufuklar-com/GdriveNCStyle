package ncommander

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

// SearchView arama sonuçları görünümünün filtre, sıralama ve kapsam ayarları.
type SearchView struct {
	SortCol         string            `json:"sort_col"` // name|path|size|mtime|ext|same ; boş = path
	SortDesc        bool              `json:"sort_desc"`
	ColFilters      map[string]string `json:"col_filters"`       // anahtarlar: name, path, ext, size, mtime, same ; boş değer = filtre yok
	GroupID         int               `json:"group_id"`          // >0 ise yalnızca bu gruptakiler
	OnlySelectedIDs []int64           `json:"only_selected_ids"` // boş değilse yalnızca bu kimlikler
}

// SearchPage sayfalı arama sonucu yanıtı.
type SearchPage struct {
	Rows         []SearchItem `json:"rows"`
	TotalVisible int          `json:"total_visible"`
	TotalAll     int          `json:"total_all"`
	VisibleBytes int64        `json:"visible_bytes"` // görünen dosyaların (dizinler hariç) toplam boyutu
	// BadFilters: columns whose filter does not parse; the view is then empty.
	BadFilters []string `json:"bad_filters"`
}

var searchViewCache struct {
	mu  sync.Mutex
	key string
	ids []int64
}

// SearchPage görünüm ölçütlerine göre filtrelenmiş ve sıralanmış bir sayfa döner.
func (m *Manager) SearchPage(view SearchView, offset, limit int) SearchPage {
	if limit <= 0 {
		limit = 200
	} else if limit > 1000 {
		limit = 1000
	}
	if offset < 0 {
		offset = 0
	}

	m.search.mu.Lock()
	defer m.search.mu.Unlock()

	items, ids, ok := m.resolveSearchViewLocked(view)
	if !ok {
		return SearchPage{Rows: []SearchItem{}, BadFilters: searchViewBadFilters(view)}
	}

	var byID map[int64]int
	lookup := func(id int64) (SearchItem, bool) {
		if id >= 1 && id <= int64(len(items)) && items[id-1].ID == id {
			return items[id-1], true
		}
		if byID == nil {
			byID = make(map[int64]int, len(items))
			for i := range items {
				byID[items[i].ID] = i
			}
		}
		idx, exists := byID[id]
		if !exists {
			return SearchItem{}, false
		}
		return items[idx], true
	}

	var visibleBytes int64
	for _, id := range ids {
		if it, found := lookup(id); found && !it.IsDir {
			visibleBytes += it.Size
		}
	}

	totalVisible := len(ids)
	start := offset
	if start > totalVisible {
		start = totalVisible
	}
	end := start + limit
	if end > totalVisible {
		end = totalVisible
	}

	rows := make([]SearchItem, 0, end-start)
	for _, id := range ids[start:end] {
		if it, found := lookup(id); found {
			rows = append(rows, it)
		}
	}

	return SearchPage{
		Rows:         rows,
		TotalVisible: totalVisible,
		TotalAll:     len(items),
		VisibleBytes: visibleBytes,
		BadFilters:   searchViewBadFilters(view),
	}
}

// SearchResolveIDs görünümün tüm kimliklerini görünüm sırasıyla döner.
func (m *Manager) SearchResolveIDs(view SearchView) []int64 {
	m.search.mu.Lock()
	defer m.search.mu.Unlock()

	_, ids, ok := m.resolveSearchViewLocked(view)
	if !ok || len(ids) == 0 {
		return []int64{}
	}
	out := make([]int64, len(ids))
	copy(out, ids)
	return out
}

func (m *Manager) resolveSearchViewLocked(view SearchView) ([]SearchItem, []int64, bool) {
	if m.search.set == nil {
		return nil, nil, false
	}
	items := m.search.itemsLocked()
	vb, err := json.Marshal(view)
	if err != nil {
		return items, computeSearchViewIDs(items, view), true
	}
	key := fmt.Sprintf("%p|%s|%d|%s", m.search.set, m.search.set.id, m.search.set.version, string(vb))

	searchViewCache.mu.Lock()
	if searchViewCache.key == key {
		ids := searchViewCache.ids
		searchViewCache.mu.Unlock()
		return items, ids, true
	}
	searchViewCache.mu.Unlock()

	ids := computeSearchViewIDs(items, view)

	searchViewCache.mu.Lock()
	searchViewCache.key = key
	searchViewCache.ids = ids
	searchViewCache.mu.Unlock()

	return items, ids, true
}

// searchPathKey makes "\\" and "/" equal for the path column filter.
func searchPathKey(s string) string { return strings.ReplaceAll(s, `\`, "/") }

// searchItemPathKey is what the path filter is matched against: the full
// path the "Tam yol" column shows (drive letter included).
func searchItemPathKey(it *SearchItem) string {
	if it.FullPath != "" {
		return searchPathKey(it.FullPath)
	}
	return searchPathKey(it.RelPath)
}

// searchViewBadFilters lists the columns whose filter does not parse, in a
// fixed order. A view with any of them matches nothing (computeSearchViewIDs)
// so that a typo never shows, or lets a job act on, the unfiltered results.
func searchViewBadFilters(view SearchView) []string {
	bad := []string{}
	for _, col := range []string{"name", "path", "ext", "size", "mtime", "same"} {
		v := strings.TrimSpace(view.ColFilters[col])
		if v == "" {
			continue
		}
		var err error
		switch col {
		case "name", "path", "ext":
			_, err = CompileSearchQuery(v, nil)
		case "size":
			_, _, err = parseSizeFilter(v)
		case "mtime":
			_, _, err = parseDateFilter(v, time.Local)
		case "same":
			err = errors.New("no known state")
			for _, tok := range strings.Split(v, ",") {
				switch strings.ToLower(strings.TrimSpace(tok)) {
				case "same", "different", "none", "unhashable":
					err = nil
				}
			}
		}
		if err != nil {
			bad = append(bad, col)
		}
	}
	return bad
}

func computeSearchViewIDs(items []SearchItem, view SearchView) []int64 {
	if len(searchViewBadFilters(view)) > 0 {
		return []int64{}
	}
	var nameQ, pathQ, extQ *CompiledQuery
	if v := view.ColFilters["name"]; v != "" {
		if q, err := CompileSearchQuery(v, nil); err == nil {
			nameQ = q
		}
	}
	if v := view.ColFilters["path"]; v != "" {
		if q, err := CompileSearchQuery(searchPathKey(v), nil); err == nil {
			pathQ = q
		}
	}
	if v := view.ColFilters["ext"]; v != "" {
		if q, err := CompileSearchQuery(v, nil); err == nil {
			extQ = q
		}
	}

	var hasSize bool
	var minSize, maxSize int64
	if v := view.ColFilters["size"]; v != "" {
		if mn, mx, err := parseSizeFilter(v); err == nil {
			hasSize = true
			minSize, maxSize = mn, mx
		}
	}

	var hasDate bool
	var fromDate, toDate time.Time
	if v := view.ColFilters["mtime"]; v != "" {
		if from, to, err := parseDateFilter(v, time.Local); err == nil {
			hasDate = true
			fromDate, toDate = from, to
		}
	}

	var sameAllowed map[string]bool
	if v := view.ColFilters["same"]; v != "" {
		allowed := make(map[string]bool)
		for _, tok := range strings.Split(v, ",") {
			switch strings.ToLower(strings.TrimSpace(tok)) {
			case "same":
				allowed[SearchHashSame] = true
			case "different":
				allowed[SearchHashDifferent] = true
			case "none":
				allowed[SearchHashNone] = true
			case "unhashable":
				allowed[SearchHashUnhashable] = true
				allowed[SearchHashError] = true
			}
		}
		if len(allowed) > 0 {
			sameAllowed = allowed
		}
	}

	var selSet map[int64]struct{}
	if len(view.OnlySelectedIDs) > 0 {
		selSet = make(map[int64]struct{}, len(view.OnlySelectedIDs))
		for _, id := range view.OnlySelectedIDs {
			selSet[id] = struct{}{}
		}
	}

	matched := make([]int, 0, len(items))
	for i := range items {
		it := &items[i]
		if view.GroupID > 0 && it.GroupID != view.GroupID {
			continue
		}
		if selSet != nil {
			if _, ok := selSet[it.ID]; !ok {
				continue
			}
		}
		if nameQ != nil && !nameQ.Match(it.Name) {
			continue
		}
		if pathQ != nil && !pathQ.Match(searchItemPathKey(it)) {
			continue
		}
		if extQ != nil && !extQ.Match(it.Ext) {
			continue
		}
		if hasSize {
			if it.IsDir || it.Size < minSize || it.Size > maxSize {
				continue
			}
		}
		if hasDate {
			if it.Mtime == nil || it.Mtime.Before(fromDate) || !it.Mtime.Before(toDate) {
				continue
			}
		}
		if sameAllowed != nil && !sameAllowed[it.HashState] {
			continue
		}
		matched = append(matched, i)
	}

	// Fold each item's sort strings once, not on every comparison.
	keys := make([]searchSortKeys, len(items))
	for _, idx := range matched {
		it := &items[idx]
		k := searchSortKeys{path: strings.ToLower(it.RelPath)}
		switch view.SortCol {
		case "name":
			k.primary = strings.ToLower(it.Name)
		case "ext":
			k.primary = strings.ToLower(it.Ext)
		}
		keys[idx] = k
	}
	sort.Slice(matched, func(i, j int) bool {
		a, b := matched[i], matched[j]
		return compareSearchItems(&items[a], &items[b], &keys[a], &keys[b], view.SortCol, view.SortDesc)
	})

	ids := make([]int64, len(matched))
	for i, idx := range matched {
		ids[i] = items[idx].ID
	}
	return ids
}

// searchSortKeys: an item's sort strings folded to lower case once per view
// computation. primary is set for the name and ext columns.
type searchSortKeys struct {
	primary string
	path    string
}

func cmpStrings(a, b string) int {
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}

func compareSearchItems(a, b *SearchItem, ka, kb *searchSortKeys, sortCol string, sortDesc bool) bool {
	var primary int
	switch sortCol {
	case "name", "ext":
		primary = cmpStrings(ka.primary, kb.primary)
	case "size":
		if a.Size < b.Size {
			primary = -1
		} else if a.Size > b.Size {
			primary = 1
		}
	case "mtime":
		if a.Mtime == nil && b.Mtime == nil {
			primary = 0
		} else if a.Mtime == nil {
			return false
		} else if b.Mtime == nil {
			return true
		} else if a.Mtime.Before(*b.Mtime) {
			primary = -1
		} else if a.Mtime.After(*b.Mtime) {
			primary = 1
		}
	case "same":
		if a.GroupID == 0 && b.GroupID == 0 {
			primary = 0
		} else if a.GroupID == 0 {
			return false
		} else if b.GroupID == 0 {
			return true
		} else if a.GroupID < b.GroupID {
			primary = -1
		} else if a.GroupID > b.GroupID {
			primary = 1
		}
	default: // "" veya "path"
		primary = cmpStrings(ka.path, kb.path)
	}

	if primary != 0 {
		if sortDesc {
			return primary > 0
		}
		return primary < 0
	}

	if c := cmpStrings(ka.path, kb.path); c != 0 {
		return c < 0
	}
	if a.RelPath != b.RelPath {
		return a.RelPath < b.RelPath
	}
	return a.ID < b.ID
}

func parseSizeFilter(s string) (min, max int64, err error) {
	cleaned := strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, s)
	if cleaned == "" {
		return 0, 0, errors.New("boş boyut filtresi")
	}

	switch {
	case strings.HasPrefix(cleaned, ">="):
		v, err := parseSizeValue(cleaned[2:])
		if err != nil {
			return 0, 0, err
		}
		return v, math.MaxInt64, nil
	case strings.HasPrefix(cleaned, "<="):
		v, err := parseSizeValue(cleaned[2:])
		if err != nil {
			return 0, 0, err
		}
		return 0, v, nil
	case strings.HasPrefix(cleaned, ">"):
		v, err := parseSizeValue(cleaned[1:])
		if err != nil {
			return 0, 0, err
		}
		if v == math.MaxInt64 {
			return 0, 0, errors.New("boyut sınırı taşması")
		}
		return v + 1, math.MaxInt64, nil
	case strings.HasPrefix(cleaned, "<"):
		v, err := parseSizeValue(cleaned[1:])
		if err != nil {
			return 0, 0, err
		}
		return 0, v - 1, nil
	}

	if strings.Contains(cleaned, "-") {
		parts := strings.Split(cleaned, "-")
		if len(parts) != 2 {
			return 0, 0, errors.New("geçersiz boyut aralığı")
		}
		lo, err := parseSizeValue(parts[0])
		if err != nil {
			return 0, 0, err
		}
		hi, err := parseSizeValue(parts[1])
		if err != nil {
			return 0, 0, err
		}
		if lo > hi {
			return 0, 0, errors.New("alt sınır üst sınırdan büyük")
		}
		return lo, hi, nil
	}

	v, err := parseSizeValue(cleaned)
	if err != nil {
		return 0, 0, err
	}
	return v, v, nil
}

func parseSizeValue(s string) (int64, error) {
	if s == "" {
		return 0, errors.New("boş boyut değeri")
	}
	idx := 0
	hasDigit := false
	hasSep := false
	for idx < len(s) {
		c := s[idx]
		if c >= '0' && c <= '9' {
			hasDigit = true
			idx++
		} else if c == '.' || c == ',' {
			if hasSep {
				return 0, errors.New("geçersiz ondalık sayı")
			}
			hasSep = true
			idx++
		} else {
			break
		}
	}
	if !hasDigit {
		return 0, errors.New("sayı bulunamadı")
	}

	numStr := strings.ReplaceAll(s[:idx], ",", ".")
	f, err := strconv.ParseFloat(numStr, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f < 0 {
		return 0, errors.New("geçersiz boyut sayısı")
	}

	var mult int64
	switch strings.ToUpper(s[idx:]) {
	case "", "B":
		mult = 1
	case "KB":
		mult = 1024
	case "MB":
		mult = 1024 * 1024
	case "GB":
		mult = 1024 * 1024 * 1024
	case "TB":
		mult = 1024 * 1024 * 1024 * 1024
	default:
		return 0, fmt.Errorf("geçersiz boyut birimi: %s", s[idx:])
	}

	val := f * float64(mult)
	if val < 0 || val >= 9223372036854775808.0 {
		return 0, errors.New("boyut taşması")
	}
	return int64(math.Round(val)), nil
}

func parseDateFilter(s string, loc *time.Location) (from, to time.Time, err error) {
	if loc == nil {
		loc = time.Local
	}
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, time.Time{}, errors.New("boş tarih filtresi")
	}
	farFuture := time.Date(9999, 12, 31, 23, 59, 59, 0, loc)

	switch {
	case strings.HasPrefix(s, ">="):
		start, _, err := parseDateToken(s[2:], loc)
		if err != nil {
			return time.Time{}, time.Time{}, err
		}
		return start, farFuture, nil
	case strings.HasPrefix(s, "<="):
		_, end, err := parseDateToken(s[2:], loc)
		if err != nil {
			return time.Time{}, time.Time{}, err
		}
		return time.Time{}, end, nil
	case strings.HasPrefix(s, ">"):
		_, end, err := parseDateToken(s[1:], loc)
		if err != nil {
			return time.Time{}, time.Time{}, err
		}
		return end, farFuture, nil
	case strings.HasPrefix(s, "<"):
		start, _, err := parseDateToken(s[1:], loc)
		if err != nil {
			return time.Time{}, time.Time{}, err
		}
		return time.Time{}, start, nil
	}

	if strings.Contains(s, "..") {
		parts := strings.Split(s, "..")
		if len(parts) != 2 {
			return time.Time{}, time.Time{}, errors.New("geçersiz tarih aralığı")
		}
		start, _, err := parseDateToken(parts[0], loc)
		if err != nil {
			return time.Time{}, time.Time{}, err
		}
		_, end, err := parseDateToken(parts[1], loc)
		if err != nil {
			return time.Time{}, time.Time{}, err
		}
		if !start.Before(end) {
			return time.Time{}, time.Time{}, errors.New("başlangıç tarihi bitişten sonra")
		}
		return start, end, nil
	}

	return parseDateToken(s, loc)
}

func parseDateToken(tok string, loc *time.Location) (start, end time.Time, err error) {
	tok = strings.TrimSpace(tok)
	if tok == "" {
		return time.Time{}, time.Time{}, errors.New("boş tarih")
	}
	parts := strings.Split(tok, "-")
	if len(parts) < 1 || len(parts) > 3 {
		return time.Time{}, time.Time{}, errors.New("geçersiz tarih biçimi")
	}
	if len(parts[0]) != 4 || !isASCIIAllDigits(parts[0]) {
		return time.Time{}, time.Time{}, errors.New("geçersiz yıl")
	}
	y, err := strconv.Atoi(parts[0])
	if err != nil || y < 1 || y > 9998 {
		return time.Time{}, time.Time{}, errors.New("geçersiz yıl")
	}
	if len(parts) == 1 {
		start = time.Date(y, 1, 1, 0, 0, 0, 0, loc)
		return start, start.AddDate(1, 0, 0), nil
	}

	if len(parts[1]) != 2 || !isASCIIAllDigits(parts[1]) {
		return time.Time{}, time.Time{}, errors.New("geçersiz ay")
	}
	m, err := strconv.Atoi(parts[1])
	if err != nil || m < 1 || m > 12 {
		return time.Time{}, time.Time{}, errors.New("geçersiz ay")
	}
	if len(parts) == 2 {
		start = time.Date(y, time.Month(m), 1, 0, 0, 0, 0, loc)
		return start, start.AddDate(0, 1, 0), nil
	}

	if len(parts[2]) != 2 || !isASCIIAllDigits(parts[2]) {
		return time.Time{}, time.Time{}, errors.New("geçersiz gün")
	}
	d, err := strconv.Atoi(parts[2])
	if err != nil || d < 1 || d > 31 {
		return time.Time{}, time.Time{}, errors.New("geçersiz gün")
	}
	start = time.Date(y, time.Month(m), d, 0, 0, 0, 0, loc)
	if start.Year() != y || int(start.Month()) != m || start.Day() != d {
		return time.Time{}, time.Time{}, errors.New("geçersiz takvim günü")
	}
	return start, start.AddDate(0, 0, 1), nil
}

func isASCIIAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}
