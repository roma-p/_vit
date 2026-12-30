package transaction

import (
	"fmt"
	"net/url"
	"slices"
	"strings"

	"vit/internal/types"
)

type TransactionID struct {
	Operation TransactionOperation
	Ref       *types.Ref
}

type TransactionOperation string

const (
	TransactionTreeChanged TransactionOperation = "TreeChanged"
	TransactionCommit      TransactionOperation = "Commit"
	TransactionBranch      TransactionOperation = "Branch"
	TransactionTag         TransactionOperation = "Tag"
	TransactionAttr        TransactionOperation = "Attr"
	TransactionMeta        TransactionOperation = "Meta"
)

func (t *TransactionID) Encode() string {
	encoded := url.QueryEscape(t.Ref.AssetPath)
	encoded = strings.ReplaceAll(encoded, "+", "%20") + "---" + string(t.Operation)
	if t.Ref.RefType != types.RefTypeEmpty {
		encoded += "---" + t.Ref.ObjectPath()
	}
	return encoded
}

func (t *TransactionID) fileName(token string) string {
	return t.Encode() + tokenSeparator + token
}

const tokenSeparator = types.TransactionTokenSeparator

func newTransactionID(op TransactionOperation, ref *types.Ref) TransactionID {
	return TransactionID{
		Operation: op,
		Ref:       ref,
	}
}

// mergeTIDs factors the transaction IDs of the operations of one transaction, keeping their order: one
// of each, and none on or under a path whose tree an operation of it already changes (a TreeChanged
// conflicts with anything there, so it protects them too). It only drops: it never asks for a lock
// wider than the operations did.
func mergeTIDs(tids []TransactionID) []TransactionID {
	merged := make([]TransactionID, 0, len(tids))
	seen := map[string]bool{}
	for _, t := range tids {
		key := t.Ref.RepoPath + "\x00" + t.Encode()
		isCovered := seen[key] || slices.ContainsFunc(tids, func(c TransactionID) bool { return coversTID(c, t) })
		if isCovered {
			continue
		}
		seen[key] = true
		merged = append(merged, t)
	}
	return merged
}

func newTransactionIDFromName(repoPath, encodedName string) (*TransactionID, error) {
	if i := strings.LastIndex(encodedName, tokenSeparator); i >= 0 {
		encodedName = encodedName[:i]
	}
	splitTransactionID := strings.Split(encodedName, "---")

	if len(splitTransactionID) < 2 || len(splitTransactionID) > 3 {
		return nil, fmt.Errorf("not a valid transaction id: %s", encodedName)
	}

	decoded := strings.ReplaceAll(splitTransactionID[0], "%20", "+")
	decoded, err := url.QueryUnescape(decoded)
	if err != nil {
		return nil, fmt.Errorf("failed to decode transaction id '%s' : %w", encodedName, err)
	}

	operation := splitTransactionID[1]
	var ref *types.Ref
	if len(splitTransactionID) == 3 {
		refSubPath := splitTransactionID[2]
		refPath := decoded + refSubPath
		ref, err = types.NewRefFromPath(repoPath, refPath)
		if err != nil {
			return nil, err
		}
	} else {
		ref = types.NewRefEmpty(repoPath, decoded)
	}

	return &TransactionID{
		Operation: TransactionOperation(operation),
		Ref:       ref,
	}, nil
}

// coversTID tells whether c protects t: c changes the tree of a path of the same repo that is t's or
// above it, c and t being two different IDs.
func coversTID(c, t TransactionID) bool {
	isTreeChange := c.Operation == TransactionTreeChanged
	isSameRepo := c.Ref.RepoPath == t.Ref.RepoPath
	isSameID := c.Operation == t.Operation && c.Encode() == t.Encode()
	return isTreeChange && isSameRepo && !isSameID && isAncestorOrSelf(c.Ref.AssetPath, t.Ref.AssetPath)
}
