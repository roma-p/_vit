package types

import "encoding/json"

type AddRequest struct {
	Src      string                     `json:"src,omitempty"`
	Branches []string                   `json:"branches,omitempty"`
	Attrs    map[string]string          `json:"attrs,omitempty"`
	Meta     map[string]json.RawMessage `json:"meta,omitempty"` // set on every branch the add creates
}
