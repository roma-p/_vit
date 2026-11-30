package types

type AddRequest struct {
	Src      string   `json:"src,omitempty"`
	Branches []string `json:"branches,omitempty"`
}
