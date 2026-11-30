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

func (m Meta) Remove(key string, t int64) error {
	if v, ok := m[key]; !ok || v.Rm {
		return NewVitError(ErrMeta, []string{fmt.Sprintf("no meta %q", key)}, []any{"key", key})
	}
	m[key] = MetaValue{T: t, Rm: true}
	return nil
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
