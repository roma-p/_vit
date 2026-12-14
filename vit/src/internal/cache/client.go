package cache

// ClientCaches are the caches a vit.Client keeps for its operations, for as long as it lives: one command,
// or a whole session.
type ClientCaches struct {
	Repos       *Repos
	TreeIndexes *TreeIndexes
	AttrIndexes *AttrIndexes
	Closures    *Closures
}

func NewClientCaches() *ClientCaches {
	return &ClientCaches{Repos: NewRepos(), TreeIndexes: NewTreeIndexes(), AttrIndexes: NewAttrIndexes(), Closures: NewClosures()}
}
