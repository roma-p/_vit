package types

import "encoding/json"

type BranchRequest struct {
	Names []string                   `json:"names"`
	Meta  map[string]json.RawMessage `json:"meta,omitempty"` // set on every new branch, over its source's
}
