package types

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// Meta holds metadata at the object level (commit, branch, tag).
// identity of an asset is defined by attributes, extra info of an oject are hold by info.
// used to store framerange, aov list, colorspace etc...
// support nested structure (unlike attributes).
type Meta map[string]MetaValue

type MetaValue struct {
	V  json.RawMessage `json:"v,omitempty"`
	T  int64           `json:"t"`
	Rm bool            `json:"rm,omitempty"`
}

func (m Meta) Set(key string, value json.RawMessage, t int64) error {
	var compact bytes.Buffer
	if err := json.Compact(&compact, value); err != nil {
		return NewVitError(
			ErrMeta,
			[]string{fmt.Sprintf("meta %q is not JSON: %v", key, err)},
			[]any{"key", key},
		)
	}
	m[key] = MetaValue{V: compact.Bytes(), T: t}
	return nil
}

// Remove leaves a dated tombstone on key
func (m Meta) Remove(key string, t int64) {
	m[key] = MetaValue{T: t, Rm: true}
}

// Overlay returns m with the keys of top over it, tombstones of top hiding the keys of m.
func (m Meta) Overlay(top Meta) Meta {
	ret := make(Meta, len(m)+len(top))
	for k, v := range m {
		ret[k] = v
	}
	for k, v := range top {
		ret[k] = v
	}
	return ret
}

func (m Meta) GetLive() map[string]json.RawMessage {
	ret := make(map[string]json.RawMessage, len(m))
	for k, v := range m {
		if !v.Rm {
			ret[k] = v.V
		}
	}
	return ret
}

// MetaAt reads the value a JSON Pointer (RFC 6901) names in live meta, its first token being the key:
// /fileDescription/settings/aov, /aovs/0.
func MetaAt(live map[string]json.RawMessage, pointer string) (json.RawMessage, bool) {
	tokens := strings.Split(strings.TrimPrefix(pointer, "/"), "/")
	for i, t := range tokens {
		tokens[i] = strings.ReplaceAll(strings.ReplaceAll(t, "~1", "/"), "~0", "~")
	}
	v, ok := live[tokens[0]]
	for _, t := range tokens[1:] {
		if !ok {
			return nil, false
		}
		v, ok = jsonChild(v, t)
	}
	return v, ok
}

func jsonChild(v json.RawMessage, token string) (json.RawMessage, bool) {
	if v = bytes.TrimSpace(v); len(v) == 0 {
		return nil, false
	}
	switch v[0] {
	case '{':
		var obj map[string]json.RawMessage
		if json.Unmarshal(v, &obj) != nil {
			return nil, false
		}
		c, ok := obj[token]
		return c, ok
	case '[':
		i, ok := jsonArrayIndex(token)
		if !ok {
			return nil, false
		}
		var arr []json.RawMessage
		if json.Unmarshal(v, &arr) != nil {
			return nil, false
		}
		if i >= len(arr) {
			return nil, false
		}
		return arr[i], true
	}
	return nil, false
}

func jsonArrayIndex(token string) (int, bool) {
	hasLeadingZero := len(token) > 1 && token[0] == '0'
	if hasLeadingZero {
		return 0, false
	}
	i, err := strconv.Atoi(token)
	if err != nil || i < 0 {
		return 0, false
	}
	return i, true
}
