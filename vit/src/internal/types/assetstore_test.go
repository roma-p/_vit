package types

import (
	"encoding/json"
	"fmt"
	"reflect"
	"testing"
	"time"
)

func storeRepo() *RepoRef { return &RepoRef{UID: "repo1"} }

func sourceOn(asset, commit string) *AssetDependency {
	return &AssetDependency{
		Type:        AssetDependencySource,
		RefSpec:     NewRefBranch(storeRepo(), asset, "base"),
		RefResolved: NewRefCommit(storeRepo(), asset, commit),
		Commit:      commit,
	}
}

func libTag(asset, name, site string) *AssetDependency {
	return &AssetDependency{
		Type:        AssetDependencySource,
		RefSpec:     NewRefTagFloating(storeRepo(), asset, "approved", site),
		RefResolved: NewRefTag(storeRepo(), asset, "approved", name, site),
		Commit:      "c-" + asset,
	}
}

func agedAsset(commits int) *Asset {
	a := &Asset{AssetUID: "uid", Commits: map[string]*AssetCommit{}, Branches: map[string]*AssetCommit{}}
	shared := func() AssetDependencies {
		deps := AssetDependencies{}
		for i := range 10 {
			deps[fmt.Sprintf(".src/lib%02d", i)] = libTag(fmt.Sprintf("lib/c%02d/surf", i), "001", "siteA")
		}
		return deps
	}
	for i := range commits {
		deps := shared()
		deps[".src/layout"] = sourceOn("sh010/layout", fmt.Sprintf("layout%03d", i))
		a.Commits[fmt.Sprintf("c%03d", i)] = &AssetCommit{
			Content: "hash", Timestamp: time.Unix(int64(i), 0).UTC(), Author: "artist", Message: "m",
			Parent: fmt.Sprintf("c%03d", i-1), Dependencies: deps, IsSnapshot: true,
		}
	}
	deps := shared()
	deps["render"] = &AssetDependency{
		Type: AssetDependencyProduct, RefSpec: NewRefBranch(storeRepo(), "render/beauty", "base"),
		RefResolved: NewRefBranch(storeRepo(), "render/beauty", "base"),
	}
	deps[".src/other_repo"] = &AssetDependency{
		Type: AssetDependencySource, RefSpec: NewRefBranch(&RepoRef{UID: "repo2"}, "x/y", "base"),
		RefResolved: NewRefCommit(&RepoRef{UID: "repo2"}, "x/y", "c1"), Commit: "c1",
	}
	deps[".src/other_site"] = libTag("lib/c99/surf", "007", "siteB")
	a.Branches["base"] = &AssetCommit{Content: "branch", Timestamp: time.Unix(9, 0).UTC(), Dependencies: deps}
	a.SetTag("approved", "siteA", "001", &AssetTag{Author: "sup", Commit: "c001", Timestamp: time.Unix(5, 0).UTC(),
		Dependencies: AssetDependencies{"render": deps["render"]}})
	return a
}

func roundTrip(t *testing.T, a *Asset) (*Asset, []byte) {
	t.Helper()
	b, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	var back Asset
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	return &back, b
}

func TestAnAssetRoundTripsThroughItsStorage(t *testing.T) {
	a := agedAsset(5)
	back, _ := roundTrip(t, a)
	if !reflect.DeepEqual(back, a) {
		t.Fatalf("round trip differs:\n got %+v\nwant %+v", back.Branches["base"].Dependencies, a.Branches["base"].Dependencies)
	}
}

func TestSharedDependenciesAreStoredOnce(t *testing.T) {
	a := agedAsset(50)
	_, b := roundTrip(t, a)
	var doc struct {
		Table dependencyTable `json:"dependency_table"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	if want := 10 + 50 + 3; len(doc.Table.Rows) != want {
		t.Fatalf("rows = %d, want %d", len(doc.Table.Rows), want)
	}
	old, err := json.Marshal(struct {
		Commits map[string]*commitFields `json:"commits"`
	}{map[string]*commitFields{"x": (*commitFields)(a.Commits["c001"])}})
	if err != nil {
		t.Fatal(err)
	}
	if per := len(b) / 50; per*3 > len(old) {
		t.Fatalf("%d bytes per commit stored, %d for one commit in the former layout", per, len(old))
	}
}

func TestTheFormerLayoutIsRead(t *testing.T) {
	a := agedAsset(3)
	type former struct {
		AssetUID string                                      `json:"asset-uid"`
		Commits  map[string]*commitFields                    `json:"commits"`
		Branches map[string]*commitFields                    `json:"branches"`
		Tags     map[string]map[string]map[string]*tagFields `json:"tags"`
	}
	f := former{AssetUID: a.AssetUID, Commits: map[string]*commitFields{}, Branches: map[string]*commitFields{}, Tags: map[string]map[string]map[string]*tagFields{}}
	for k, c := range a.Commits {
		f.Commits[k] = (*commitFields)(c)
	}
	for k, c := range a.Branches {
		f.Branches[k] = (*commitFields)(c)
	}
	f.Tags["approved"] = map[string]map[string]*tagFields{"siteA": {"001": (*tagFields)(a.Tags["approved"]["siteA"]["001"])}}
	b, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	var back Asset
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(&back, a) {
		t.Fatal("former layout read differently")
	}
}

func TestStoredDependenciesAreNotShared(t *testing.T) {
	back, _ := roundTrip(t, agedAsset(2))
	back.Commits["c000"].Dependencies[".src/lib00"].RefResolved.TagName = "999"
	if got := back.Commits["c001"].Dependencies[".src/lib00"].RefResolved.TagName; got != "001" {
		t.Fatalf("editing one commit's dependency changed another's: %s", got)
	}
}
