package types

type ProductAddRequest struct {
	Create    bool          `json:"create,omitempty"`    // create the target asset when it does not exist
	Mount     string        `json:"mount,omitempty"`     // with Create: name of the mount to create it on, in its repo; none is master
	Classes   ClassRules    `json:"classes,omitempty"`   // with Create: the rules giving its files their class, classes of its repo
	Subassets SubassetRules `json:"subassets,omitempty"` // with Create: the rules naming the parts of its content
}
