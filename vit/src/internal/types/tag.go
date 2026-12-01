package types

type TagRequest struct {
	Family  string `json:"family"`
	Message string `json:"message,omitempty"`
}
