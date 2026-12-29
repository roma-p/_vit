package types

type LsRequest struct {
	Lineage   int  `json:"lineage,omitempty"`   // generations of producers to walk up: 0 none, -1 all
	Subassets bool `json:"subassets,omitempty"` // a branch's subassets, detected in its workspace now (a commit or tag shows its own always)
}
