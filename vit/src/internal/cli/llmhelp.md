# vit — guide for agents

## How to use this guide

- Describe vit only from this guide and from what vit itself returns. Do not invent a command, a flag,
  an error or a behaviour that is not written here.
- When unsure, ask vit: `vit <command> -h`, `vit dev schema` (every command, flag and result as JSON),
  `vit ls <path>`, `vit status <branch>`, `vit meta ls <ref>`, `vit log`. If vit cannot tell either,
  say you do not know.
- Section "What vit does not do" lists what users often expect and vit does not offer: do not work
  around it silently.

## What vit is

vit versions heavy production files (scenes, caches, renders) on a shared filesystem. A repository is a
folder holding **assets**; each asset has **branches** you work in, immutable **snapshots** and
published **tags**. Every one of them is a plain folder of the repository that you open with your usual
tools.

vit never merges files: scenes and images cannot be merged line by line, so two versions are never
combined, you choose one. Snapshots and tags are read-only because they are shared: everyone reading a
version sees the same files.

## Why vit

vit is a project to bring some git-like features (versions, branches, tags, history) to the files a
production makes, without a pipeline of scripts around them. It borrows git's ideas, not its model: no
merge, no staging area, no checkout.

- One binary, no server, no database: the repository is a folder, its history is files under `.vit`.
  A pipeline can drive vit through its CLI or its generated Python API, but needs no code of its own to
  version files.
- What works on a laptop works in a studio: the same binary on a local disk or on a shared filesystem
  (NFS), for one artist or many at the same time. Operations on different assets do not block each other.
- No production vocabulary is built in: an asset is a path, and what it is (a shot, a character, a task)
  is told by its attributes.

## Concepts

- **asset**: what vit versions, a folder at a path of the repository (`shot/sh010/lgt`). An asset cannot
  sit inside another asset.
- **branch**: a line of work of an asset, the only writable folder: `<asset>/branches/branch-<name>`.
  `vit add` creates the branch `base`.
- **snapshot**: an immutable commit of a branch, made by `vit snapshot`, presented read-only in
  `<asset>/snapshots/`. It copies only the changed files, and it keeps a copy of the branch's meta.
- **tag**: a published version, numbered in a family: `<asset>/tags/<family>/<family>-001`, `-002`...
  Tagging a branch that has changes snapshots it first, then tags that snapshot.
- **source**: another asset an asset reads. It is pinned to one version and presented read-only in a
  folder of the consumer's workspace. A source added from a branch or a tag family (without `@name=`)
  follows it: `vit source pull` moves it to the latest version; a source added from a commit stays.
- **product**: an asset made by another one (renders, caches), created with `vit product add`. The origin
  writes into the product's folder inside its own workspace; snapshotting or tagging the origin also
  commits, and tags, its products that changed. A product is its own asset so that two assets can read
  each other's products (lighting reads the comp, comp reads the lighting) without a cycle.
- **attributes**: `key=value` strings on an asset that describe what it is (`seq`, `shot`, `task`...).
  `vit query` finds assets by attributes.
- **meta**: technical facts of one object (a branch, a commit, a tag version), each key holding any JSON
  value. A snapshot copies its branch's meta; a tag shows its commit's meta, overridden by its own.

## Presentation: what you see on disk

vit presents every object as a folder; you never copy files out of vit.

- `<asset>/branches/branch-<name>`: the branch, writable.
- `<asset>/snapshots/snapshot-<branch>-<key>` and `<asset>/tags/<family>/<family>-<NNN>`: read-only.
- Inside a branch, snapshot or tag folder, each **source** is a folder named after the source: a link to
  the version of the provider it is pinned to (for example `beauty -> .../products/sh010/beauty/tags/publish/publish-002`).
  A snapshot keeps the sources pinned when it was made, under the same names.
- Inside the origin's **branch** folder, each **product** is a folder named after the product: a link to
  the product's own branch, where the origin writes. A snapshot or a tag of the origin links, under the
  same name, the product version captured with it; a snapshot that captured no new version of a product
  has no folder for it.

Link files in scenes with paths **relative to the scene file**, never absolute paths: a scene reads its
source as `beauty/<file>` next to it (in Houdini `$HIP/beauty/<file>`); Maya, Nuke and Blender resolve
such relative paths too. The same scene opened from a
snapshot or a tag then reads the versions pinned there, and a scene moved to another machine or mount
point still finds its files. An absolute path would point to one place only, often the live branch, and
the scene would not read what was snapshotted with it.

## Under the hood: blob, store, workspace

- The **blob** (`.vit/blob/<asset>/`) holds the files' bytes: one tree per commit, read-only, and one per
  branch, writable. A snapshot copies only the files that changed into a new commit tree.
- The **store** (`.vit/store/`) holds the metadata: the tree of assets, each asset's commits, branches,
  tags, sources and meta, and the attributes. `.vit/history/` holds the activity log.
- The **workspace** is every folder you see outside `.vit`: vit presents objects there with hard links to
  the blob, so a presented file takes no extra space, and editing a file of a branch folder edits that
  branch's blob file itself. Sources and products are symbolic links between presented folders.
- Never edit `.vit` by hand: everything there is written by vit.

## Classes: what a snapshot does with each file

- A repo declares **classes** of files, each with a **versioning policy**: `copy` (a snapshot copies the
  files changed into the commit, the branch keeps them), `move` (a snapshot moves them into the commit,
  the branch is emptied of them: renders) or `ignore` (they stay on the branch, never in a commit:
  caches). `vit class add <name> <copy|move|ignore>` declares a class or gives one a policy; `vit class
  ls` lists them. Every repo has the class `default`, `copy` unless given another policy.
- An asset maps its files to classes with ordered **class rules** `pattern=class`, given at its creation:
  `vit add <path> <src> --classes "*=default,cache=cache_to_keep,cache/junk=cache_volatile,img=image"`
  (and `vit product add ... --create --classes ...`, with the classes of the product's repo). A pattern
  is relative to the asset's root: `*` and `?` within a name, `**` for any number of folders; a pattern
  naming a folder covers everything under it. The last rule matching a file gives its class; a file no
  rule matches is `default`. A class the repo does not declare is `InvalidInput`. `vit ls <asset>`
  shows its rules.
- A file whose class is `ignore` is left out of `vit status` and of every snapshot: changing it never
  makes the branch changed, and a folder whose files are all ignored is not even walked (caches cost
  nothing). A file committed before its class became `ignore` shows as removed, and the next snapshot
  leaves it out; the branch keeps it. A branch made from a branch is its last snapshot plus the source branch's
  ignored files, copied as they are; one made from a snapshot or a tag has none. `vit add` puts the
  source's ignored files on the new asset's branches, not in its first commit.
- A file whose class is `move` leaves the branch at the snapshot for the snapshot's folder, with no copy
  (a folder whose files are all moved leaves whole); a file written in the branch since is left there.
  A commit holds the moved files its branch has, inheriting none from the last commit: the next snapshot
  without new renders has none, and the earlier ones keep theirs. A new branch has no moved file, made from a branch or a
  snapshot; `vit add` puts the source's moved files in the first commit only.

## Subassets: the named parts of an asset

- An asset names the parts of its content with ordered **subasset rules** `name[flags]=template`, given
  at its creation: `vit add <path> <src> --subassets "scene[primary]=scene.hip,thumb[preview]=thumb.jpg,
  aov_{aov}[preview]=render/{aov}/{aov}.####.exr"` (and `vit product add ... --create --subassets ...`).
  A template is a folder (`proxy/`: every file under it), a file, or a sequence (`####` is the frame
  number); `{var}` is a part of one name, and the name may use the template's variables (`aov_{aov}`
  gives `aov_beauty`, `aov_diffuse`). Flags: `preview` (a thumbnail to show, many allowed), `primary`
  (the file to open: one at most, a file with no variable). The last rule matching a file wins. `vit ls
  <asset>` shows its rules.
- Every commit records the subassets found in its content (a snapshot, a tag of a changed branch, an
  add's first commit, a product's commit). `vit ls <object>` lists them with their paths relative to the
  object's folder, a sequence's frame range and missing frames, and flags. A branch records none:
  `vit ls <branch> --subassets` detects them in its workspace now, as a snapshot would.
- `vit ls <ref>#<name>` shows one subasset with its absolute path in the object's folder (a sequence's
  path has its `####`), and `vit ls <ref>::<path>` lists a folder of the object (`::` alone is its root)
  or describes a file: its size, path, subasset and class. A commit or a tag is read from what its
  commit recorded, with no walk on disk; a branch from its workspace.
- `vit ls <ref> --path` prints only the absolute path of an object (its presented folder; a floating
  tag's is its version's) or of a part of one, for a program to open: `houdini "$(vit ls
  lgt@tag=publish#scene --path)"`. In JSON, `vit ls` gives it as `abs_path`. A folder of the repo or an
  asset is `InvalidInput`, an object not presented `PointerNotFound`.

## Recipes: assets planned from inputs

- A recipe is a Lua file declaring `recipe "name" { ... }`, written for `vit_api = 1`: its inputs (`str`
  with a Lua pattern, `enum`, `int`, `path`, or `list { <one of them> }`; required unless `optional`, a
  `default`), the attributes
  computed from them, the asset path from the attributes (`asset_path = ":/$seq/$shot/$task"`), and what
  to set on the asset. `$name` and `${name:03}` are replaced by an input or an attribute, `$$` is a `$`.
  It runs in a sandbox: no files, no processes, 2 s at most.
- A recipe is named by any path: a file (absolute, relative, or `:/` from the repo root), or the ref of
  a part of an asset of recipes (`:/lib/recipes@tag=approved#add_task`, `...::add_task.lua`), read where
  `vit ls --path` finds it. `vit recipe ls <path>` lists the recipes of a file, a folder or an object,
  with their inputs and where they were read (a floating tag pinned to its version).
- `vit recipe run <recipe> key=value...` does what the recipe plans from its inputs, in one transaction,
  all or nothing: the add of its asset (path, attributes, src, message, branches, meta, classes,
  subassets, mount), then its sources, then its products (their targets created), then its `tags`
  (`tags = { "approved" }`: the asset tagged once done, its sources in the version; a later recipe of
  the same run may source that tag). The asset's meta
  records the recipe under `recipe` (its name and where it was read). An asset that exists fails the run
  (`on_exists = "fail"`, the default) or is kept (`"skip"`: its missing sources and products are added,
  the run can be replayed); an `optional` source that does not resolve is skipped. It lists each step,
  done or skipped. `--dry-run` gives the plan and does nothing. An `asset_path` with an empty part (an
  optional input not given) is refused.
- A list input is given comma-separated (`shots=10,20,30 tasks=anim,lgt`), each item checked by its type;
  in a function it is a Lua list (`for _, s in ipairs(i.shots)`), in a string `$shots` is the list
  joined by commas, and a call may give a Lua list to a list input of the recipe it calls.
- A recipe calls recipes with `children = { { recipe = "add_asset", input = { path = "$seq/anim" } }, ... }`
  (or a function of the inputs returning that list, for a loop). A name is the recipe next to the
  caller: `name.lua` in its folder, of the same version of an asset of recipes; a ref or a `:/` path
  names one elsewhere. A child sees only the inputs it is given (the caller's `$` replaced first). A
  recipe may have an `asset_path`, children, or both: its asset comes first, then its children, depth
  first, the whole tree in one transaction; an asset added twice is kept or refused by `on_exists`. A
  recipe calling itself, or calls deeper than 16, are refused. The asset's `recipe` meta records the
  chain of calls (`add_seq > add_shot > add_asset`); `--dry-run` lists each recipe with an asset and its
  chain.

## Mount points: a repo on several disks

A studio puts scenes on a fast disk and caches on a big slow one; a repo can span both.

- `master` is the repo root: it holds the whole `.vit` (store, history, locks, caches) and, by default,
  the blobs and workspaces of every asset. A **mount** is another directory, on another disk, holding the
  blobs and workspaces of the assets created on it. A mount has a name and a UID, the same on every
  site, and a path of its own on each site; every workstation of a site mounts a disk at the same path.
- `vit mount add <name> <path>` declares a mount: the directory must exist, be apart from every repo and
  mount, and take hard links (the workspaces are hard links to the blobs). It gets a `.vit-mount` folder,
  its marker and its blobs. `vit mount ls` lists the mounts of this site with their status: `ok`,
  `missing` (the path is not on this workstation), `unmarked` (another disk is mounted there).
- `vit add <path> <src> --mount <name>` creates an asset on a mount, and `vit product add <origin>
  <target> <name> --create --mount <name>` a product on a mount of the target's repo. The disk is chosen
  once, at creation: the branches, snapshots and tags of the asset are there too, and an asset never
  moves to another disk. Without `--mount`, an asset is on `master`.
- vit runs from a workspace on a mount as from one under the repo root: a path there is read relative to
  the mount root, which mirrors the repo's tree, and `:/` is the mount root.
- A source or a product is a symlink: relative within one root (a repo, or a mount), absolute across two
  (a mount, another repo).
- `vit ls` tells the mount of an asset not on `master`: `sim  [slow]` in a directory, a `mount` line for
  an asset or an object, a `mount` field in JSON.
- Not yet: changing the path of a mount on a site (its workspaces would have to be presented again).

## Naming things

- Refs: `<asset>@branch=<name>`, `<asset>@commit=<id>`, `<asset>@snapshot=<key>`, `<asset>@tag=<family>`
  (the latest version of the family) and `<asset>@tag=<family>@name=<NNN>` (one version, e.g. `001`).
- A presented folder stands for its object: `shot/sh010/lgt/branches/branch-base` is
  `shot/sh010/lgt@branch=base`, a snapshot folder is its commit.
- A part of an object follows its ref: `#<name>` a subasset (`lgt@tag=publish#aov_beauty`), `::<path>` a
  file or folder relative to the object's folder (`lgt@tag=publish::render/beauty`), never both, no
  `..`. Only `vit ls` and the recipes read a part, and a path under an object's folder is that part for it
  (`.../publish-003/render/beauty` is `lgt@tag=publish@name=003::render/beauty`). Every other command
  takes the whole object: a part given to it is `InvalidInput`, and a path under an object's folder
  stands for the object.
- Relative paths are read from the current directory. A path starting with `:/` is read from the root of
  the repository holding the current directory (`:/lib/char/hero`).

## Machine contract

- With `--json`, stdout carries one JSON object per line. Read the line whose `"type"` is `"output"` (the
  result) or `"error"`. Lines of type `"progress"` report file copies.
- An error has a `type` and a stable `name`. Types: `standard` (a known refusal), `usage` (the command
  was called wrongly), `internal` and `unexpected` (a fault of vit or of the environment).
- Errors worth knowing, and what to do:
  - `NoRepo`: the path is in no vit repository; on a mount, its repo does not declare the mount at that
    path (the disk is mounted elsewhere than the repo says).
  - `PathNotFound`, `NotAnAsset`, `PointerNotFound`, `AssetObjectNotFound`: what was named does not
    exist, or is not of the expected kind; check it with `vit ls`.
  - `PathTaken`, `AssetObjectAlreadyExists`, `DependencyAlreadyExists`: it exists already.
  - `NestedRepo`: `vit init` inside an existing repository or mount, or `vit mount add` of a directory in
    one.
  - `HardlinkNotSupported`: `vit mount add` of a directory where hard links do not work: pick another.
  - `NoChangeToCommit`: no file and no dependency changed since the last snapshot; nothing to retry.
  - `BranchDirty`: files of the branch changed (`extra`: `changed_files`, and the first ten as `files`);
    snapshot it before branching from it.
  - `CircularDependency`: the source would make an asset depend on itself.
  - `ProductTargetNotFound`: `product add` needs `--create` to make the target.
  - `TransactionConflict`: another operation is working on the same object; retry a little later.
  - `TransactionLost`: nothing was recorded; retry.
  - `ConcurrentWrite`: the change was recorded, but another process may have overwritten a change made
    at the same time; check `vit log` before doing anything else.
- Exit codes: 0 success, 1 error, 2 usage error. No command asks a question.
- With `--json`, stderr only carries warnings and errors; `-v` or `--debug` adds more.

## Session: many commands, one process

`vit session` keeps vit running and reads commands on stdin, one JSON-RPC 2.0 request per line; it answers
each on stdout, one line, with the id of its request. Commands run at once and keep their caches between
them (the tree, the attributes and the dependencies of each repository), so a program running many
commands should use a session rather than one `vit` per command. Every command is done as the user who
started the session: a session serves one user.

- `{"jsonrpc":"2.0","id":7,"method":"run","params":{"cwd":"<dir>","args":["--json","ls","anim"]}}`:
  runs one command line from `cwd` (relative paths and `:/` are read from it); the answer is
  `{"jsonrpc":"2.0","id":7,"result":{"exit":0,"stdout":"...","stderr":"..."}}`, the output whole.
- With `"stream": true` in the params of `run`, each line of the output is sent as soon as it is written,
  in a notification `{"jsonrpc":"2.0","method":"output","params":{"id":7,"stream":"stdout","line":"..."}}`
  (progress included), and the answer only carries `exit`.
- `{"jsonrpc":"2.0","method":"cancel","params":{"id":7}}` cancels the command 7 (no answer of its own).
- `{"jsonrpc":"2.0","id":8,"method":"subscribe","params":{"cwd":"<dir>","paths":["shot/sh010"]}}` follows
  an asset, or a directory and everything under it (assets created later included); the answer is
  `{"subscription":1}`. Every change written there is then sent as a notification
  `{"jsonrpc":"2.0","method":"changed","params":{"subscription":1,"repo":"...","asset":"shot/sh010/lgt","command":"tag","by":"alice"}}`:
  at once for the commands of the session, within about 2 s for any other process. `"command":"all"`
  means anything may have changed (the history was reset): read again. `unsubscribe {"subscription":1}`
  stops it. Nothing is watched while no subscription is open.
- Answers come in the order commands end, not the order they were sent: match them by id. An id still
  running is refused (-32600), and so is a `run` without id.
- A line that is not JSON answers error -32700, an unknown method -32601, `run` without `args` -32602, a
  failure of vit itself -32603 (the session goes on).
- The session ends when stdin closes, once every command is answered.

## Typical workflows

```sh
vit add shot/sh010/lgt ./scene --attr seq=sq010,shot=sh010,task=lgt   # new asset, with branch base
# edit the files of shot/sh010/lgt/branches/branch-base, then:
vit status shot/sh010/lgt@branch=base                       # files and dependencies changed
vit snapshot shot/sh010/lgt@branch=base "relight" --meta 'frames={"in":1001,"out":1100}'
vit tag shot/sh010/lgt@branch=base publish "for comp"       # snapshots pending changes, then tags

vit product add shot/sh010/lgt@branch=base :/products/sh010/beauty beauty --create
# render into shot/sh010/lgt/branches/branch-base/beauty, then snapshot or tag the origin

vit add shot/sh010/cmp ./scene --attr seq=sq010,shot=sh010,task=cmp   # a comp reading the render
vit source add shot/sh010/cmp@branch=base :/products/sh010/beauty@tag=publish beauty
vit source pull shot/sh010/cmp@branch=base --all            # move to the latest publish
vit source push :/products/sh010/beauty@tag=publish         # move every consumer of it

vit branch add shot/sh010/lgt@branch=base wip               # a variant of a branch without changed files
vit meta set shot/sh010/lgt@branch=base fps=24 dcc=houdini  # values: JSON when valid, else a string
vit meta ls shot/sh010/lgt@branch=base fps
vit attr set shot/sh010/lgt department=lighting
vit query --eq task=lgt --fetch seq,shot                    # assets by attributes
# a second disk is mounted at ../slow on every workstation:
vit mount add slow ../slow                                  # a mount point of the repo
vit product add shot/sh010/lgt@branch=base :/caches/sh010/sim sim --create --mount slow
vit mount ls
vit ls :/caches/sh010                                       # sim  [slow]
vit ls shot/sh010/lgt                                       # branches and tags of an asset
vit ls shot/sh010/cmp@branch=base --lineage 1               # what it reads and who produced it
vit log                                                     # what happened in the repository
```

## Rules

- Write only in branch folders. Snapshot and tag folders are read-only and shared.
- Write a product only through its folder in the origin's workspace.
- `status` lists the files and the dependencies (sources, products) changed since the last snapshot; a
  snapshot commits a dependency change alone too.
- Branch from a branch only when none of its files changed (`BranchDirty`); its dependencies changed
  since the last snapshot are inherited by the new branch.
- `source push` moves the branches whose source follows the pushed tag family or branch. Readers in a
  repository not mounted on this machine are listed under `unreachable` and not moved: push again from a
  machine that sees both repositories.
- `ls` of an object shows its provenance only with `--lineage <N|all>` (generations of producers);
  `all` walks the whole history and gets slow on long ones.
- `--meta` and `meta set` replace the whole value of a key; `meta ls` can read inside a value with a
  JSON Pointer (`/frames/in`).

## What vit does not do

- It does not merge two versions.
- It has no checkout or switch: every branch, snapshot and tag already has its own folder.
- It cannot rename or delete a branch, and it has no command to clean old versions.
- It does not share versions between sites or repositories over the network yet.
- `meta set` and `meta rm` cannot change part of a value, only whole keys.

## Commands
