// Package validate holds the device-configuration rules. It is shared by the
// API (reject bad writes) and the agent (never apply a bad config, even if the
// server sends one), so the two can never disagree.
package validate

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
)

// FieldError says which field is wrong and why.
type FieldError struct {
	Field   string `json:"field"`
	Message string `json:"message"`
}

func (e FieldError) Error() string { return e.Field + ": " + e.Message }

// DefaultConfig is used when a device is created without an explicit config.
const DefaultConfig = `{"capture_interval_s":30,"light_mode":"auto","upload_bandwidth_kbps":512,"night_mode":{"enabled":false,"start":"22:00","end":"05:00"}}`

var hhmm = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)

// Validate checks a raw JSON config. On success it returns the compacted JSON
// and no errors; otherwise it returns every problem found, sorted by field.
func Validate(raw []byte) ([]byte, []FieldError) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var top map[string]any
	if err := dec.Decode(&top); err != nil || top == nil {
		return nil, []FieldError{{Field: "$", Message: "config must be a JSON object"}}
	}
	if dec.More() {
		return nil, []FieldError{{Field: "$", Message: "unexpected data after the JSON object"}}
	}

	var errs []FieldError
	add := func(field, msg string) { errs = append(errs, FieldError{Field: field, Message: msg}) }

	allowed := map[string]bool{
		"capture_interval_s": true, "light_mode": true,
		"upload_bandwidth_kbps": true, "night_mode": true,
	}
	for k := range top {
		if !allowed[k] {
			add(k, "unknown field")
		}
	}

	checkInt(top, "capture_interval_s", 5, 3600, add)
	checkInt(top, "upload_bandwidth_kbps", 1, 100000, add)

	if v, ok := top["light_mode"]; !ok {
		add("light_mode", "is required")
	} else if s, isStr := v.(string); !isStr || (s != "on" && s != "off" && s != "auto") {
		add("light_mode", `must be one of "on", "off", "auto"`)
	}

	checkNight(top, add)

	if len(errs) > 0 {
		sort.Slice(errs, func(i, j int) bool {
			if errs[i].Field != errs[j].Field {
				return errs[i].Field < errs[j].Field
			}
			return errs[i].Message < errs[j].Message
		})
		return nil, errs
	}
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err != nil {
		return nil, []FieldError{{Field: "$", Message: "config is not valid JSON"}}
	}
	return buf.Bytes(), nil
}

func checkInt(top map[string]any, key string, lo, hi int64, add func(string, string)) {
	v, ok := top[key]
	if !ok {
		add(key, "is required")
		return
	}
	num, ok := v.(json.Number)
	if !ok {
		add(key, "must be an integer")
		return
	}
	i, err := num.Int64()
	if err != nil {
		add(key, "must be an integer")
		return
	}
	if i < lo || i > hi {
		add(key, fmt.Sprintf("must be between %d and %d", lo, hi))
	}
}

func checkNight(top map[string]any, add func(string, string)) {
	v, ok := top["night_mode"]
	if !ok {
		add("night_mode", "is required")
		return
	}
	nm, ok := v.(map[string]any)
	if !ok {
		add("night_mode", "must be an object")
		return
	}
	for k := range nm {
		if k != "enabled" && k != "start" && k != "end" {
			add("night_mode."+k, "unknown field")
		}
	}
	enabled := false
	if e, ok := nm["enabled"]; !ok {
		add("night_mode.enabled", "is required")
	} else if b, isBool := e.(bool); !isBool {
		add("night_mode.enabled", "must be true or false")
	} else {
		enabled = b
	}
	for _, k := range []string{"start", "end"} {
		val, present := nm[k]
		if !present {
			if enabled {
				add("night_mode."+k, "is required when night mode is enabled")
			}
			continue
		}
		s, isStr := val.(string)
		if !isStr || !hhmm.MatchString(s) {
			add("night_mode."+k, `must be a 24-hour time in "HH:MM" format`)
		}
	}
}
