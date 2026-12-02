package types

type LsRequest struct {
	Lineage int `json:"lineage,omitempty"` // generations of producers to walk up: 0 none, -1 all
}
