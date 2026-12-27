package types

type VitCommand string

const (
	CommandInit       VitCommand = "init"
	CommandAdd        VitCommand = "add"
	CommandCommit     VitCommand = "commit"
	CommandBranch     VitCommand = "branch"
	CommandTag        VitCommand = "tag"
	CommandSourceAdd  VitCommand = "source-add"
	CommandSourcePull VitCommand = "source-pull"
	CommandSourcePush VitCommand = "source-push"
	CommandProductAdd VitCommand = "product-add"
	CommandAttrSet    VitCommand = "attr-set"
	CommandAttrRm     VitCommand = "attr-rm"
	CommandMetaSet    VitCommand = "meta-set"
	CommandMetaRm     VitCommand = "meta-rm"
	CommandMountAdd   VitCommand = "mount-add"
	CommandClassAdd   VitCommand = "class-add"
)
