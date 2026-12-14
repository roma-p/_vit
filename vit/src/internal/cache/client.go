package cache

// ClientCaches are the caches a vit.Client keeps for its operations, for as long as it lives: one command,
// or a whole session.
type ClientCaches struct {
	Repos       *Repos
	TreeIndexes *TreeIndexes
	AttrIndexes *AttrIndexes
	Closures    *Closures
	Assets      *Assets // caught up by TreeIndexes
}

func NewClientCaches() *ClientCaches {
	assets := NewAssets()
	return &ClientCaches{
		Repos:       NewRepos(),
		TreeIndexes: NewTreeIndexes(assets),
		AttrIndexes: NewAttrIndexes(),
		Closures:    NewClosures(),
		Assets:      assets,
	}
}
