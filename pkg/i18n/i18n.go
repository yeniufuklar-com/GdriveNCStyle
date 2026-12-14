// Package i18n translates backend log and status messages into the
// language selected in the UI. It reads the same lang/lang_XX.json
// dictionaries as the frontend. Every call carries its Turkish text as the
// fallback, so a missing key, a missing dictionary or Turkish itself always
// produces the original message.
package i18n

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"sync"
	"sync/atomic"
)

type dict struct {
	lang  string
	texts map[string]string
}

var current atomic.Pointer[dict]

// verbCheck caches, per key, whether the translated format string uses the
// same fmt verbs in the same order as the Turkish fallback.
var verbCheck sync.Map // map[string]bool, keyed by lang + "\x00" + key

var verbPattern = regexp.MustCompile(`%[-+# 0]*(?:\[(\d+)\])?[0-9]*(?:\.[0-9]+)?([a-zA-Z%])`)

// Load installs the dictionary for lang from a lang_XX.json document.
// Turkish, an empty document or an unparsable one clears the dictionary so
// the fallback text is used.
func Load(lang string, jsonText string) error {
	if lang == "" || lang == "tr" || jsonText == "" {
		current.Store(nil)
		return nil
	}
	texts := map[string]string{}
	if err := json.Unmarshal([]byte(jsonText), &texts); err != nil {
		current.Store(nil)
		return err
	}
	current.Store(&dict{lang: lang, texts: texts})
	return nil
}

// Lang returns the language of the loaded dictionary ("tr" when none).
func Lang() string {
	if d := current.Load(); d != nil {
		return d.lang
	}
	return "tr"
}

// T returns the translation of key, or fallback when there is none.
func T(key, fallback string) string {
	d := current.Load()
	if d == nil {
		return fallback
	}
	if s, ok := d.texts[key]; ok && s != "" {
		return s
	}
	return fallback
}

// Tf formats the translation of key with args, like fmt.Sprintf. When the
// translation's verbs do not match the fallback's, the fallback is used, so
// a bad translation can never garble a message.
func Tf(key, fallback string, args ...any) string {
	format := fallback
	if d := current.Load(); d != nil {
		if s, ok := d.texts[key]; ok && s != "" && sameVerbs(d.lang, key, s, fallback) {
			format = s
		}
	}
	return fmt.Sprintf(format, args...)
}

func sameVerbs(lang, key, translated, fallback string) bool {
	cacheKey := lang + "\x00" + key
	if v, ok := verbCheck.Load(cacheKey); ok {
		return v.(bool)
	}
	ok := equalArgVerbs(argVerbs(translated), argVerbs(fallback))
	verbCheck.Store(cacheKey, ok)
	return ok
}

// argVerbs maps each argument index (1-based) to the verb that formats it,
// following fmt's rules for explicit indexes such as %[2]d. A format that
// uses one argument with two different verbs yields nil.
func argVerbs(format string) map[int]byte {
	verbs := map[int]byte{}
	next := 1
	for _, m := range verbPattern.FindAllStringSubmatch(format, -1) {
		verb := m[2][0]
		if verb == '%' {
			continue
		}
		idx := next
		if m[1] != "" {
			n, err := strconv.Atoi(m[1])
			if err != nil || n < 1 {
				return nil
			}
			idx = n
		}
		if prev, seen := verbs[idx]; seen && prev != verb {
			return nil
		}
		verbs[idx] = verb
		next = idx + 1
	}
	return verbs
}

func equalArgVerbs(a, b map[int]byte) bool {
	if a == nil || b == nil || len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}
