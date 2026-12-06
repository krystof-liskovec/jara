package jara

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
)

// mergeConfigChanges applies what a command changed in its configuration
// (mine, relative to base, the file it read) to theirs, the file as another
// command left it meanwhile. Settings and the entries of map settings (a
// remote, a binding) merge one by one; only the same one changed both ways
// conflicts.
func mergeConfigChanges(base, mine, theirs []byte) ([]byte, error) {
	merged, err := mergeConfigObjects(base, mine, theirs, "")
	if err != nil {
		return nil, err
	}
	return json.Marshal(merged)
}

// mergeConfigObjects merges the top-level object (within empty) or one map
// setting's entries (within names the setting).
func mergeConfigObjects(base, mine, theirs []byte, within string) (map[string]json.RawMessage, error) {
	var b, m, t map[string]json.RawMessage
	for _, part := range []struct {
		data []byte
		into *map[string]json.RawMessage
	}{{base, &b}, {mine, &m}, {theirs, &t}} {
		if len(bytes.TrimSpace(part.data)) == 0 || bytes.Equal(bytes.TrimSpace(part.data), []byte("null")) {
			*part.into = map[string]json.RawMessage{}
			continue
		}
		if err := json.Unmarshal(part.data, part.into); err != nil {
			return nil, err
		}
	}
	keys := slices.Sorted(maps.Keys(b))
	for key := range m {
		if _, ok := b[key]; !ok {
			keys = append(keys, key)
		}
	}
	merged := maps.Clone(t)
	if merged == nil {
		merged = map[string]json.RawMessage{}
	}
	for _, key := range keys {
		baseValue, mineValue, theirValue := b[key], m[key], t[key]
		if sameConfigJSON(baseValue, mineValue) {
			continue // this command left it alone
		}
		switch {
		case sameConfigJSON(theirValue, baseValue) || sameConfigJSON(theirValue, mineValue):
			if mineValue == nil {
				delete(merged, key)
			} else {
				merged[key] = mineValue
			}
		case within == "" && isConfigObject(baseValue, mineValue, theirValue):
			inner, err := mergeConfigObjects(baseValue, mineValue, theirValue, key)
			if err != nil {
				return nil, err
			}
			if merged[key], err = json.Marshal(inner); err != nil {
				return nil, err
			}
		default:
			if within != "" {
				key = within + "." + key
			}
			return nil, fmt.Errorf("another command changed the same setting (%s) meanwhile; retry the command", key)
		}
	}
	return merged, nil
}

// sameConfigJSON compares two JSON values, ignoring formatting and key order;
// a missing value equals only another missing one.
func sameConfigJSON(a, b json.RawMessage) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return bytes.Equal(a, b)
	}
	cx, _ := json.Marshal(x)
	cy, _ := json.Marshal(y)
	return bytes.Equal(cx, cy)
}

// isConfigObject reports whether each present value is a JSON object.
func isConfigObject(values ...json.RawMessage) bool {
	for _, value := range values {
		trimmed := bytes.TrimSpace(value)
		if value != nil && !bytes.Equal(trimmed, []byte("null")) && (len(trimmed) == 0 || trimmed[0] != '{') {
			return false
		}
	}
	return true
}
