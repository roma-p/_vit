package types

import "encoding/json"

type TagRequest struct {
	Family  string                     `json:"family"`
	Message string                     `json:"message,omitempty"`
	Meta    map[string]json.RawMessage `json:"meta,omitempty"` // set on the tag version, over its commit's
}
