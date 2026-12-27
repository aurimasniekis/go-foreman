package identity

import (
	"context"
	"time"

	"github.com/aurimasniekis/go-x/auth/sqlstore"
	"github.com/aurimasniekis/go-x/auth/token"
	"github.com/aurimasniekis/go-x/auth/webapi"
	"github.com/aurimasniekis/go-x/sqlitedb"
)

// Tokens keeps API tokens. When a signed-in user creates or revokes one of
// their own, it confirms the session and the account in the transaction that
// writes, as Store does for changes of the account.
type Tokens struct {
	sqlstore.TokenStore[webapi.TokenScope]
	users *Store
}

// NewTokens returns the token store in the database of users.
func NewTokens(users *Store) Tokens {
	return Tokens{TokenStore: sqlstore.Tokens[webapi.TokenScope](users.db.DB), users: users}
}

// Insert implements token.Store.
func (t Tokens) Insert(ctx context.Context, r token.Record[webapi.TokenScope], digest []byte) error {
	return t.users.changeAccount(ctx, "token.insert", r.OwnerID, func(tx *sqlitedb.Tx) error {
		return t.InsertTx(ctx, tx, r, digest)
	})
}

// Revoke implements token.Store.
func (t Tokens) Revoke(ctx context.Context, id string, at time.Time) error {
	// The owner of a token never changes, so it can be read before.
	r, err := t.Get(ctx, id)
	if err != nil {
		return err
	}
	return t.users.changeAccount(ctx, "token.revoke", r.OwnerID, func(tx *sqlitedb.Tx) error {
		return t.RevokeTx(ctx, tx, id, at)
	})
}
