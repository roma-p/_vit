package types

import (
	"net/url"
	"strings"
	"time"
)

type HistoryEntry struct {
	UID       string     `json:"uid"`
	Command   VitCommand `json:"command"`
	AssetPath string     `json:"asset_path,omitempty"`
	Ref       *Ref       `json:"ref,omitempty"`
	Message   string     `json:"message,omitempty"`
	User      string     `json:"user"`
	Thumbnail string     `json:"thumbnail,omitempty"`
	Timestamp time.Time  `json:"timestamp"`

	Details string `json:"details,omitempty"` // human readable description of each operation

	NodeID string       `json:"node_id,omitempty"`
	Attrs  []AttrChange `json:"attrs,omitempty"`

	Aborted string `json:"aborted,omitempty"` // uid of an entry whose change failed
	Tx      string `json:"tx,omitempty"`      // token of the transaction, on an entry recorded before its write
}

// TransactionTokenSeparator ends a transaction file name, before the token of its transaction.
const TransactionTokenSeparator = "---tx="

func TransactionFileToken(name string) string {
	if i := strings.LastIndex(name, TransactionTokenSeparator); i >= 0 {
		return name[i+len(TransactionTokenSeparator):]
	}
	return ""
}

// TransactionShardDepth is how many leading levels of an asset path name the directory holding
// its transaction files: a path shallower than that has its own directory.
const TransactionShardDepth = 2

const transactionShardPrefix = "s"

func TransactionShardPrefix(assetPath string) string {
	return PathPrefix(assetPath, TransactionShardDepth)
}

// PathPrefix is the first n levels of an internal path.
func PathPrefix(p string, n int) string {
	p = strings.Trim(p, "/")
	if p == "" || n <= 0 {
		return ""
	}
	parts := strings.Split(p, "/")
	return strings.Join(parts[:min(n, len(parts))], "/")
}

func PathDepth(p string) int {
	if p = strings.Trim(p, "/"); p == "" {
		return 0
	}
	return strings.Count(p, "/") + 1
}

// TransactionShardName is the directory name, under the transaction directory, of a shard prefix.
func TransactionShardName(prefix string) string {
	return transactionShardPrefix + url.PathEscape(prefix)
}

func TransactionShardOfName(name string) (string, bool) {
	rest, ok := strings.CutPrefix(name, transactionShardPrefix)
	if !ok {
		return "", false
	}
	prefix, err := url.PathUnescape(rest)
	return prefix, err == nil
}

type AttrChange struct {
	Key     string `json:"key"`
	Value   string `json:"value,omitempty"`
	Removed bool   `json:"removed,omitempty"`
}
