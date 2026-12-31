package cli

import (
	"vit/internal/cli/clicore"
	"vit/internal/types"
)

func init() {
	// Set rootCmd after initialization to avoid circular dependency with genpy command!
	rootCmd = &cmdDefinition
}

var cmdDefinition = clicore.CmdTree{
	Name:        "vit",
	Description: "a versionning control software for vfx",
	SubCommands: map[string]*clicore.CmdTree{
		"init": {
			Name:        "Init",
			Description: "Initialize a repository",
			Run:         runInit,
			ArgParser:   clicore.NewArgParser("init", []string{"path"}, []string{}),
			ResultType:  types.StringResult{},
		},
		"add": {
			Name:        "Add",
			Description: "Add a new asset to repository",
			Run:         runAdd,
			ArgParser:   buildAddArgParser(),
			ResultType:  types.StringResult{},
		},
		"status": {
			Name:        "Status",
			Description: "List all non committed change for a given branch",
			Run:         runStatus,
			ArgParser:   buildStatusArgParser(),
			ResultType:  types.StatusResult{},
		},
		"log": {
			Name:        "Log",
			Description: "Show the project-wide activity log (newest first)",
			Run:         runLog,
			ArgParser:   buildLogArgParser(),
			ResultType:  types.HistoryLogResult{},
		},
		"query": {
			Name:        "Query",
			Description: "Find assets by their attributes, and fetch attribute values",
			Run:         runQuery,
			ArgParser:   buildQueryArgParser(),
			ResultType:  types.QueryResult{},
		},
		"ls": {
			Name:        "Ls",
			Description: "List a directory's children, an asset's branches/tags, or an object's details + sources",
			Run:         runLs,
			ArgParser:   buildLsArgParser(),
			ResultType:  types.LsResult{},
		},
		"snapshot": {
			Name:        "Snapshot",
			Description: "Snapshot a given branch if there is change to snapshot",
			Run:         runSnapshot,
			ArgParser:   buildSnapshotArgParser(),
			ResultType:  types.StringResult{},
		},
		"branch": {
			Name:        "Branch",
			Description: "Manage branches",
			SubCommands: map[string]*clicore.CmdTree{
				"add": {
					Name:        "Add branch",
					Description: "Create one or more branches from a branch/commit/tag/snapshot (source branch must be clean)",
					Run:         runBranchAdd,
					ArgParser:   buildBranchAddArgParser(),
					ResultType:  types.StringListResult{},
				},
			},
		},
		"attr": {
			Name:        "Attr",
			Description: "Manage the attributes of an asset or a directory",
			SubCommands: map[string]*clicore.CmdTree{
				"set": {
					Name:        "Set attributes",
					Description: "Set attributes (key=value) on an asset or a directory",
					Run:         runAttrSet,
					ArgParser:   buildAttrSetArgParser(),
					ResultType:  types.AttrResult{},
				},
				"rm": {
					Name:        "Remove attributes",
					Description: "Remove attributes from an asset or a directory",
					Run:         runAttrRm,
					ArgParser:   buildAttrRmArgParser(),
					ResultType:  types.AttrResult{},
				},
				"ls": {
					Name:        "List attributes",
					Description: "List the attributes of an asset or a directory",
					Run:         runAttrLs,
					ArgParser:   buildAttrLsArgParser(),
					ResultType:  types.AttrResult{},
				},
			},
		},
		"class": {
			Name:        "Class",
			Description: "Manage the classes of files of a repo and their versioning policies (copy, move, ignore)",
			SubCommands: map[string]*clicore.CmdTree{
				"add": {
					Name:        "Add class",
					Description: "Declare a class of files with its versioning policy, or give a class that policy",
					Run:         runClassAdd,
					ArgParser:   buildClassAddArgParser(),
					ResultType:  types.ClassResult{},
				},
				"ls": {
					Name:        "List classes",
					Description: "List the classes of the repo with their versioning policies, default first",
					Run:         runClassLs,
					ArgParser:   buildClassLsArgParser(),
					ResultType:  types.ClassResult{},
				},
			},
		},
		"mount": {
			Name:        "Mount",
			Description: "Manage the mount points of a repo: disks besides the repo root holding blobs and workspaces",
			SubCommands: map[string]*clicore.CmdTree{
				"add": {
					Name:        "Add mount",
					Description: "Declare a directory on another disk as a mount point of the repo",
					Run:         runMountAdd,
					ArgParser:   buildMountAddArgParser(),
					ResultType:  types.MountResult{},
				},
				"ls": {
					Name:        "List mounts",
					Description: "List the mount points of the repo on this site, master first",
					Run:         runMountLs,
					ArgParser:   buildMountLsArgParser(),
					ResultType:  types.MountResult{},
				},
			},
		},
		"recipe": {
			Name:        "Recipe",
			Description: "Read and run recipes: Lua files that plan an asset from inputs",
			SubCommands: map[string]*clicore.CmdTree{
				"ls": {
					Name:        "List recipes",
					Description: "List the recipes of a recipe file, a folder or an object (a path or a ref, ref#name, ref::path), with their inputs",
					Run:         runRecipeLs,
					ArgParser:   buildRecipeLsArgParser(),
					ResultType:  types.RecipeLsResult{},
				},
				"run": {
					Name:        "Run recipe",
					Description: "Run a recipe (a path or a ref, ref#name, ref::path) with its inputs as key=value: its asset, sources and products in one transaction (--dry-run: the plan only)",
					Run:         runRecipeRun,
					ArgParser:   buildRecipeRunArgParser(),
					ResultType:  types.RecipeRunResult{},
				},
			},
		},
		"meta": {
			Name:        "Meta",
			Description: "Manage the meta of a commit, a branch or a tag version",
			SubCommands: map[string]*clicore.CmdTree{
				"set": {
					Name:        "Set meta",
					Description: "Set meta (key=value, JSON or string) on a commit, a branch or a tag version",
					Run:         runMetaSet,
					ArgParser:   buildMetaSetArgParser(),
					ResultType:  types.MetaResult{},
				},
				"rm": {
					Name:        "Remove meta",
					Description: "Remove meta from a commit, a branch or a tag version",
					Run:         runMetaRm,
					ArgParser:   buildMetaRmArgParser(),
					ResultType:  types.MetaResult{},
				},
				"ls": {
					Name:        "List meta",
					Description: "List the meta of a commit, a branch or a tag, or some keys or paths of them",
					Run:         runMetaLs,
					ArgParser:   buildMetaLsArgParser(),
					ResultType:  types.MetaResult{},
				},
			},
		},
		"tag": {
			Name:        "Tag",
			Description: "Tag a given ref",
			Run:         runTag,
			ArgParser:   buildTagArgParser(),
			ResultType:  types.StringResult{},
		},
		"product": {
			Name:        "Product",
			Description: "Manage products",
			SubCommands: map[string]*clicore.CmdTree{
				"add": {
					Name:        "Add product",
					Description: "Attach an origin branch as producer of a target branch (created if missing; --create to also create a missing target asset)",
					Run:         runProductAdd,
					ArgParser:   buildProductAddArgParser(),
					ResultType:  types.StringResult{},
				},
			},
		},
		"source": {
			Name:        "Souce",
			Description: "Manage sources",
			SubCommands: map[string]*clicore.CmdTree{
				"add": {
					Name:        "Add source",
					Description: "Add a new source to asset",
					Run:         runSourceAdd,
					ArgParser:   buildSourceAddArgParser(),
					ResultType:  types.StringResult{},
				},
				"pull": {
					Name:        "Pull sources",
					Description: "Update an asset's sources to their latest pinned version",
					Run:         runSourcePull,
					ArgParser:   buildSourcePullArgParser(),
					ResultType:  types.SourcePullResult{},
				},
				"push": {
					Name:        "Push source",
					Description: "Re-pin every live consumer of a floating tag family or branch",
					Run:         runSourcePush,
					ArgParser:   buildSourcePushArgParser(),
					ResultType:  types.SourcePushResult{},
				},
			},
		},
		"dev": {
			Name:        "Dev",
			Description: "Developer and internal commands",
			SubCommands: map[string]*clicore.CmdTree{
				"genpy": {
					Name:        "GenPy",
					Description: "Generate Python API client",
					Run:         runGenPy,
					ArgParser:   clicore.NewArgParser("genpy", []string{"output"}, []string{}),
					NoAPI:       true, // Don't include this command in generated APIs
				},
				"gen-skill": {
					Name:        "GenSkill",
					Description: "Write the agent guide (vit --help-llm) as SKILL.md and AGENTS.md into a directory",
					Run:         runGenSkill,
					ArgParser:   clicore.NewArgParser("gen-skill", []string{"output"}, []string{}),
					NoAPI:       true,
				},
				"schema": {
					Name:        "Schema",
					Description: "Describe every command and its result as JSON, for programs driving vit",
					Run:         runDevSchema,
					ArgParser:   clicore.NewArgParser("schema", []string{}, []string{}),
					NoAPI:       true,
				},
				"genrust": {
					Name:        "GenRust",
					Description: "Generate Rust API client",
					Run:         runGenRust,
					ArgParser:   clicore.NewArgParser("genrust", []string{"output"}, []string{}),
					NoAPI:       true,
				},
			},
		},
	},
}
