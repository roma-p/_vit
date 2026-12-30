package types

import "encoding/json"

type AddRequest struct {
	Src       string                     `json:"src,omitempty"`
	Message   string                     `json:"message,omitempty"` // of the first commit, "Asset creation" by default
	Branches  []string                   `json:"branches,omitempty"`
	Attrs     map[string]string          `json:"attrs,omitempty"`
	Meta      map[string]json.RawMessage `json:"meta,omitempty"`      // set on every branch the add creates
	Mount     string                     `json:"mount,omitempty"`     // name of the mount to create the asset on; none is master
	Classes   ClassRules                 `json:"classes,omitempty"`   // the rules giving its files their class
	Subassets SubassetRules              `json:"subassets,omitempty"` // the rules naming the parts of its content
}
