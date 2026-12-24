package github

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"

	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

var _ tickets.Stores = (*System)(nil)

// StoreOf implements tickets.Stores. A ticket's store is its issue
// tracker, which everyone who works from that repository's issues shares,
// so its id comes from the repository's GitHub id: the same for all of
// them, and through renames and transfers. It is hashed, so the branches it
// names don't spell out which repository holds the issues.
func (s *System) StoreOf(ctx context.Context, id ident.TicketID) (ident.StoreID, error) {
	r, _, err := s.route(id)
	if err != nil {
		return "", err
	}
	s.storesMu.Lock()
	defer s.storesMu.Unlock()
	if got, ok := s.stores[r.project]; ok {
		return got, nil
	}
	var repo struct {
		ID int64 `json:"id"`
	}
	if err := s.api.Call(ctx, "GET", "repos/"+r.project, nil, &repo); err != nil {
		return "", err
	}
	if repo.ID <= 0 {
		return "", fmt.Errorf("github: repos/%s has no id", r.project)
	}
	got := repoStore(repo.ID)
	s.stores[r.project] = got
	return got, nil
}

// repoStore is the store id of the GitHub repository with id: 'g', never
// local mode's 's', and ten hex digits of its hash.
func repoStore(id int64) ident.StoreID {
	sum := sha256.Sum256([]byte("github.com/repository/" + strconv.FormatInt(id, 10)))
	return ident.StoreID("g" + hex.EncodeToString(sum[:5]))
}
