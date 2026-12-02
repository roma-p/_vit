package types

type SourceUpdate struct {
	Name      string `json:"name"`
	RefSpec   *Ref   `json:"ref_spec"`
	OldTarget *Ref   `json:"old_target"`
	OldCommit string `json:"old_commit"`
	NewTarget *Ref   `json:"new_target"`
	NewCommit string `json:"new_commit"`
	SrcUID    string `json:"src_uid"`
}
