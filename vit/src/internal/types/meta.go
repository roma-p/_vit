package types

import (
	"bytes"
	"encoding/json"
	"fmt"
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
