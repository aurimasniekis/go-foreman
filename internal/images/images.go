// Package images keeps the list of approved container images.
package images

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/aurimasniekis/go-x/apperr"
	"github.com/aurimasniekis/go-x/sqlitedb"
	"github.com/aurimasniekis/go-x/ulid"

	"github.com/aurimasniekis/go-foreman/internal/store"
)

// Image is an approved image.
type Image struct {
	ID          string    `json:"id"`
	Ref         string    `json:"ref" doc:"Name with tag or digest, such as ghcr.io/acme/agent:1.4 or …@sha256:…"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	Default     bool      `json:"default" doc:"Used by tasks that name no image"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// Input creates or changes an image.
type Input struct {
	Ref         string `json:"ref" minLength:"1" maxLength:"255"`
	Name        string `json:"name" minLength:"1" maxLength:"100"`
	Description string `json:"description,omitempty" maxLength:"1000"`
	Default     bool   `json:"default,omitempty"`
}

// Service manages images.
type Service struct{ st *store.Store }

// New returns the service.
func New(st *store.Store) *Service { return &Service{st: st} }

//nolint:gochecknoglobals // compiled once
var refRE = regexp.MustCompile(`^[a-z0-9]+([._-][a-z0-9]+)*(:[0-9]+)?(/[a-z0-9]+([._-][a-z0-9]+)*)*(:[A-Za-z0-9_][A-Za-z0-9_.-]{0,127})?(@sha256:[a-f0-9]{64})?$`)

// CheckRef reports whether ref is a valid image reference.
func CheckRef(ref string) error {
	if len(ref) > 255 || !refRE.MatchString(ref) {
		return apperr.New(apperr.CodeInvalid, "%q is not an image reference such as ghcr.io/acme/agent:1.4", ref)
	}
	return nil
}

const columns = `id, ref, name, description, is_default, created_at, updated_at`

func scan(row func(...any) error) (Image, error) {
	var i Image
	var c, u int64
	err := row(&i.ID, &i.Ref, &i.Name, &i.Description, &i.Default, &c, &u)
	if errors.Is(err, sql.ErrNoRows) {
		return i, apperr.New(apperr.CodeNotFound, "no such image")
	}
	i.CreatedAt, i.UpdatedAt = sqlitedb.FromMillis(c), sqlitedb.FromMillis(u)
	return i, err
}

// List returns every image, the default first.
func (s *Service) List(ctx context.Context) ([]Image, error) {
	rows, err := s.st.Read().QueryContext(ctx, `SELECT `+columns+` FROM images ORDER BY is_default DESC, name COLLATE NOCASE`)
	return store.Collect(rows, err, func(r *sql.Rows) (Image, error) { return scan(r.Scan) })
}

// Get returns an image by ID.
func (s *Service) Get(ctx context.Context, id string) (Image, error) {
	return scan(s.st.Read().QueryRowContext(ctx, `SELECT `+columns+` FROM images WHERE id = ?`, id).Scan)
}

func check(in *Input) error {
	in.Ref, in.Name = strings.TrimSpace(in.Ref), strings.TrimSpace(in.Name)
	var v apperr.Validation
	v.Check(CheckRef(in.Ref) == nil, "ref", "is not an image reference such as ghcr.io/acme/agent:1.4")
	v.Check(in.Name != "", "name", "is required")
	return v.Err()
}

func (s *Service) write(ctx context.Context, tx *sqlitedb.Tx, action, id string, in Input) error {
	if in.Default {
		if _, err := tx.ExecContext(ctx, `UPDATE images SET is_default = 0 WHERE is_default = 1 AND id <> ?`, id); err != nil {
			return err
		}
	}
	return s.st.Record(ctx, tx, store.Change{Kind: "image", Action: action, ID: id, Name: in.Ref})
}

func taken(err error, ref string) error {
	if sqlitedb.IsConstraint(err) {
		return apperr.New(apperr.CodeAlreadyExists, "%s is already listed", ref)
	}
	return err
}

// Create approves an image. The first one becomes the default.
func (s *Service) Create(ctx context.Context, in Input) (Image, error) {
	if err := check(&in); err != nil {
		return Image{}, err
	}
	id, err := ulid.NewPrefixed("img")
	if err != nil {
		return Image{}, err
	}
	err = s.st.Tx(ctx, "image.create", func(tx *sqlitedb.Tx) error {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM images`).Scan(&n); err != nil {
			return err
		}
		in.Default = in.Default || n == 0
		now := tx.NowMillis()
		if _, err := tx.ExecContext(ctx, `INSERT INTO images (id, ref, name, description, is_default, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			id, in.Ref, in.Name, in.Description, in.Default, now, now); err != nil {
			return taken(err, in.Ref)
		}
		return s.write(ctx, tx, "create", id, in)
	})
	if err != nil {
		return Image{}, err
	}
	return s.Get(ctx, id)
}

// Update changes an image. Tasks that name its old reference keep it.
func (s *Service) Update(ctx context.Context, id string, in Input, match func(Image) error) (Image, error) {
	if err := check(&in); err != nil {
		return Image{}, err
	}
	if match != nil {
		cur, err := s.Get(ctx, id)
		if err != nil {
			return Image{}, err
		}
		if err := match(cur); err != nil {
			return Image{}, err
		}
	}
	err := s.st.Tx(ctx, "image.update", func(tx *sqlitedb.Tx) error {
		ok, err := store.Changed(ctx, tx, `UPDATE images SET ref = ?, name = ?, description = ?, is_default = max(is_default, ?), updated_at = ? WHERE id = ?`,
			in.Ref, in.Name, in.Description, in.Default, tx.NowMillis(), id)
		if err != nil {
			return taken(err, in.Ref)
		}
		if !ok {
			return apperr.New(apperr.CodeNotFound, "no such image")
		}
		return s.write(ctx, tx, "update", id, in)
	})
	if err != nil {
		return Image{}, err
	}
	return s.Get(ctx, id)
}

// Delete removes an image from the list. The default stays until another
// one is made the default.
func (s *Service) Delete(ctx context.Context, id string) error {
	return s.st.Tx(ctx, "image.delete", func(tx *sqlitedb.Tx) error {
		var ref string
		var def, n int
		err := tx.QueryRowContext(ctx, `SELECT ref, is_default, (SELECT count(*) FROM images) FROM images WHERE id = ?`, id).Scan(&ref, &def, &n)
		if errors.Is(err, sql.ErrNoRows) {
			return apperr.New(apperr.CodeNotFound, "no such image")
		}
		if err != nil {
			return err
		}
		if def == 1 && n > 1 {
			return apperr.New(apperr.CodeConflict, "make another image the default first")
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM images WHERE id = ?`, id); err != nil {
			return err
		}
		return s.st.Record(ctx, tx, store.Change{Kind: "image", Action: "delete", ID: id, Name: ref})
	})
}
