package vit

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"vit/internal/fsutil"
	"vit/internal/types"
)

// ls of a part of a tag reads it from the tag's commit: a subasset with its frames and path, a folder with
// its files and their sizes, the root, a file with its subasset and class; an unknown one is not found.
func TestLsListsAPartOfATag(t *testing.T) {
	env, lgt, _ := newInnerEnv(t)
	must(env.client.Tag(ctx(), lgt, types.TagRequest{Family: "publish"}))
	tag := env.abs("seq10/lgt") + "@tag=publish"
	presented := env.abs("seq10/lgt/tags/publish/publish-001")

	beauty := must(env.client.Ls(ctx(), tag+"#aov_beauty", types.LsRequest{}))
	if beauty.Kind != "subasset" || beauty.Subasset.First != 1001 || beauty.Subasset.Last != 1003 || beauty.Subasset.Missing != 1 {
		t.Errorf("#aov_beauty: %+v", beauty.Subasset)
	}
	if want := filepath.Join(presented, "render", "beauty", "beauty.####.exr"); beauty.AbsPath != want {
		t.Errorf("#aov_beauty is at %q, want %q", beauty.AbsPath, want)
	}
	if !strings.HasSuffix(beauty.Path, "@tag=publish@name=001#aov_beauty") {
		t.Errorf("#aov_beauty is named %q, want the tag's name and the subasset", beauty.Path)
	}

	isListed := func(inner string, want ...string) {
		t.Helper()
		r := must(env.client.Ls(ctx(), tag+inner, types.LsRequest{}))
		var got []string
		for _, e := range r.Entries {
			if e.IsDir {
				got = append(got, e.Name+"/")
				continue
			}
			got = append(got, e.Name)
		}
		if r.Kind != "folder" || !slices.Equal(got, want) {
			t.Errorf("%s: %s %v, want a folder of %v", inner, r.Kind, got, want)
		}
	}
	isListed("::", "render/", "scene.hip")
	isListed("::render", "beauty/")
	isListed("::render/beauty/", "beauty.1001.exr", "beauty.1003.exr")

	frame := must(env.client.Ls(ctx(), tag+"::render/beauty/beauty.1003.exr", types.LsRequest{}))
	isFrame := frame.Kind == "file" && frame.File.Size == int64(len("render/beauty/beauty.1003.exr")) &&
		frame.File.Subasset == "aov_beauty" && frame.File.Class == "image" && frame.File.Policy == types.PolicyMove
	if !isFrame {
		t.Errorf("a frame: %s %+v", frame.Kind, frame.File)
	}
	if want := filepath.Join(presented, "render", "beauty", "beauty.1003.exr"); frame.AbsPath != want {
		t.Errorf("the frame is at %q, want %q", frame.AbsPath, want)
	}

	lines := append(beauty.ToStringSlice(), frame.ToStringSlice()...)
	for _, want := range []string{"  kind   : sequence", "  frames : 1001-1003, 2 frames, 1 missing", "  subasset : aov_beauty", "  class    : image (move)"} {
		if !slices.Contains(lines, want) {
			t.Errorf("ls reads %q, want the line %q", lines, want)
		}
	}

	for _, missing := range []string{"#aov_spec", "::render/beauty/beauty.2000.exr", "::comp"} {
		if _, err := env.client.Ls(ctx(), tag+missing, types.LsRequest{}); !types.IsErrCode(err, types.ErrPathNotFound) {
			t.Errorf("%s: %v, want %s", missing, err, types.ErrPathNotFound)
		}
	}
}

// ls of a part of a branch reads it from its workspace, its subassets detected now.
func TestLsListsAPartOfABranch(t *testing.T) {
	env, lgt, _ := newInnerEnv(t)
	beauty := must(env.client.Ls(ctx(), lgt+"#aov_beauty", types.LsRequest{}))
	if beauty.Kind != "subasset" || beauty.Subasset.Frames != 2 {
		t.Errorf("#aov_beauty: %+v", beauty.Subasset)
	}
	folder := must(env.client.Ls(ctx(), lgt+"::render/beauty", types.LsRequest{}))
	if folder.Kind != "folder" || len(folder.Entries) != 2 || folder.Entries[0].Name != "beauty.1001.exr" {
		t.Errorf("::render/beauty: %s %+v", folder.Kind, folder.Entries)
	}
	scene := must(env.client.Ls(ctx(), lgt+"::scene.hip", types.LsRequest{}))
	if scene.Kind != "file" || scene.File.Subasset != "scene" || scene.File.Class != "default" {
		t.Errorf("::scene.hip: %s %+v", scene.Kind, scene.File)
	}
	if _, err := env.client.Ls(ctx(), lgt+"::comp", types.LsRequest{}); !types.IsErrCode(err, types.ErrPathNotFound) {
		t.Errorf("::comp: %v, want %s", err, types.ErrPathNotFound)
	}
}

// A workspace path under an object's folder names that part of the object for ls, the same as its ref
// with ::; any other command takes the whole object.
func TestAWorkspacePathUnderAnObjectNamesAPartOfIt(t *testing.T) {
	env, lgt, ws := newInnerEnv(t)
	must(env.client.Tag(ctx(), lgt, types.TagRequest{Family: "publish"}))
	presented := env.abs("seq10/lgt/tags/publish/publish-001")

	frame := must(env.client.Ls(ctx(), filepath.Join(presented, "render", "beauty", "beauty.1003.exr"), types.LsRequest{}))
	if frame.Kind != "file" || frame.File.Subasset != "aov_beauty" || !strings.HasSuffix(frame.Path, "@tag=publish@name=001::render/beauty/beauty.1003.exr") {
		t.Errorf("a frame of the tag: %s %q %+v", frame.Kind, frame.Path, frame.File)
	}
	folder := must(env.client.Ls(ctx(), filepath.Join(presented, "render"), types.LsRequest{}))
	if folder.Kind != "folder" || len(folder.Entries) != 1 || folder.Entries[0].Name != "beauty" {
		t.Errorf("a folder of the tag: %s %+v", folder.Kind, folder.Entries)
	}
	if whole := must(env.client.Ls(ctx(), presented, types.LsRequest{})); whole.Kind != "object" {
		t.Errorf("the tag's folder: %s, want the whole object", whole.Kind)
	}

	writeFile(t, filepath.Join(ws, "notes", "a.txt"), "a")
	branchFolder := must(env.client.Ls(ctx(), filepath.Join(ws, "notes"), types.LsRequest{}))
	if branchFolder.Kind != "folder" || len(branchFolder.Entries) != 1 || !strings.HasSuffix(branchFolder.Path, "@branch=base::notes") {
		t.Errorf("a folder of the branch: %s %q %+v", branchFolder.Kind, branchFolder.Path, branchFolder.Entries)
	}
	status := must(env.client.Status(ctx(), filepath.Join(ws, "notes")))
	if !status.HasChange() {
		t.Errorf("the status of a folder of the branch is not the branch's: %+v", status)
	}
}

// ls --path gives only the absolute path of an object or a part of one: a floating tag's is its version's
// folder; a folder of the repo and an asset have none, nor an object whose presentations are lost.
func TestLsPathGivesTheAbsolutePathOfAnObjectOrAPart(t *testing.T) {
	env, lgt, ws := newInnerEnv(t)
	added := env.abs("seq10/lgt") + "@commit=" + env.headCommitID("seq10/lgt")
	must(env.client.Tag(ctx(), lgt, types.TagRequest{Family: "publish"}))
	tag := env.abs("seq10/lgt") + "@tag=publish"
	presented := env.abs("seq10/lgt/tags/publish/publish-001")

	cases := map[string]string{
		lgt:                                     ws,
		tag:                                     presented,
		tag + "#scene":                          filepath.Join(presented, "scene.hip"),
		tag + "#aov_beauty":                     filepath.Join(presented, "render", "beauty", "beauty.####.exr"),
		tag + "::render/beauty":                 filepath.Join(presented, "render", "beauty"),
		tag + "::render/beauty/beauty.1001.exr": filepath.Join(presented, "render", "beauty", "beauty.1001.exr"),
		lgt + "::scene.hip":                     filepath.Join(ws, "scene.hip"),
	}
	for ref, want := range cases {
		r, err := env.client.Ls(ctx(), ref, types.LsRequest{Path: true})
		if err != nil || r.Kind != "path" || !slices.Equal(r.ToStringSlice(), []string{want}) {
			t.Errorf("ls %s --path: %+v (%v), want %q", ref, r, err, want)
		}
	}

	presentations := fsutil.StorePath(env.repoPath, types.StoreKindRefs, fsutil.StoreID("seq10/lgt"), ".json")
	if err := os.Remove(presentations); err != nil {
		t.Fatal(err)
	}
	for ref, code := range map[string]string{
		env.abs("seq10"):      types.ErrInvalidInut,
		env.abs("seq10/lgt"):  types.ErrInvalidInut,
		added:                 types.ErrPointerNotFound,
		added + "::scene.hip": types.ErrPointerNotFound,
	} {
		if _, err := env.client.Ls(ctx(), ref, types.LsRequest{Path: true}); !types.IsErrCode(err, code) {
			t.Errorf("ls %s --path: %v, want %s", ref, err, code)
		}
	}
}

// -- FILE LOCAL -------------------------------------------------------------

func newInnerEnv(t *testing.T) (*locksEnv, string, string) {
	env := newLocksEnv(t)
	must(env.client.ClassAdd(ctx(), env.repoPath, "image", types.PolicyMove))
	src := t.TempDir()
	writeFile(t, filepath.Join(src, "scene.hip"), "scene")
	ws := must(env.client.Add(ctx(), env.abs("seq10/lgt"), types.AddRequest{
		Src:     src,
		Classes: types.ClassRules{{Pattern: "render", Class: "image"}},
		Subassets: types.SubassetRules{
			{Name: "scene", Template: "scene.hip", Flags: []types.SubassetFlag{types.SubassetPrimary}},
			{Name: "aov_{aov}", Template: "render/{aov}/{aov}.####.exr"},
		},
	})).String
	for _, frame := range []string{"render/beauty/beauty.1001.exr", "render/beauty/beauty.1003.exr"} {
		writeFile(t, filepath.Join(ws, frame), frame)
	}
	return env, env.branch("seq10/lgt"), ws
}
