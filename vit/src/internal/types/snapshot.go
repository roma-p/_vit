package types

import "encoding/json"

type SnapshotRequest struct {
	Message string                     `json:"message,omitempty"`
	Meta    map[string]json.RawMessage `json:"meta,omitempty"` // set on the new commit only, over its branch's
}
