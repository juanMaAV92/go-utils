package postgres_test

import (
	"context"
	"embed"
	"errors"
	"log"
	"net/http"
	"time"

	apierrors "github.com/juanMaAV92/go-utils/errors"
	"github.com/juanMaAV92/go-utils/logger"
	"github.com/juanMaAV92/go-utils/pagination"
	"github.com/juanMaAV92/go-utils/postgres"
	"github.com/juanMaAV92/go-utils/web"
)

//go:embed testdata/migrations/*.sql
var migrations embed.FS

type User struct {
	ID        int64      `db:"id,omitzero"`
	Name      string     `db:"name"`
	Email     string     `db:"email"`
	CreatedAt time.Time  `db:"created_at,omitzero"`
	UpdatedAt time.Time  `db:"updated_at,autoupdate"`
	DeletedAt *time.Time `db:"deleted_at,softdelete"`
}

// Not SELECT *: a new column would break the replicas that do not know it yet.
const userColumns = `id, name, email, created_at, updated_at, deleted_at`

var usersTable = postgres.NewTable[User]("users")

// Users is a repository. It does not know whether it runs in a transaction.
type Users struct{ db *postgres.DB }

func (r Users) Find(ctx context.Context, id int64) (User, error) {
	user, err := postgres.One[User](ctx, r.db, `SELECT `+userColumns+` FROM users WHERE id = $1 AND deleted_at IS NULL`, id)
	if errors.Is(err, postgres.ErrNotFound) {
		return user, apierrors.ErrNotFound("user not found").WithCause(err)
	}
	return user, err
}

func (r Users) Create(ctx context.Context, user *User) error {
	err := usersTable.Insert(ctx, r.db, user) // fills ID and CreatedAt
	if errors.Is(err, postgres.ErrDuplicateRecord) {
		return apierrors.ErrConflict("the email is taken").WithCause(err)
	}
	return err
}

func (r Users) Rename(ctx context.Context, id int64, name string) (int64, error) {
	return usersTable.Update(ctx, r.db, postgres.Set{"name": name}, postgres.Where("id = ?", id))
}

func (r Users) Search(ctx context.Context, text, sort string, page pagination.Params) (pagination.Page[User], error) {
	filter := postgres.NewFilter().
		And("deleted_at IS NULL").
		AndIf(text != "", "name ILIKE ?", postgres.Contains(text)).
		Sort(sort, map[string]string{"name": "name", "date": "created_at"}).
		OrderBy("id").
		Page(page)
	return postgres.Paginate[User](ctx, r.db, filter, `SELECT `+userColumns+` FROM users`)
}

type Roles interface {
	Assign(ctx context.Context, userID int64, role string) error
}

// Transactions is all that a service needs from this package. Its tests use a double.
type Transactions interface {
	Tx(ctx context.Context, fn func(ctx context.Context) error, opts ...postgres.TxOption) error
}

type Service struct {
	tx     Transactions
	users  Users
	roles  Roles
	forget func(ctx context.Context, id int64)
}

func (s Service) Register(ctx context.Context, user *User) error {
	return s.tx.Tx(ctx, func(ctx context.Context) error {
		if err := s.users.Create(ctx, user); err != nil {
			return err
		}
		if err := s.roles.Assign(ctx, user.ID, "member"); err != nil {
			return err // the user is undone too
		}
		return postgres.AfterCommit(ctx, func(ctx context.Context) { s.forget(ctx, user.ID) })
	})
}

func Example() {
	ctx := context.Background()
	logs := logger.New("users", "production")

	cfg, err := postgres.ConfigFromEnv("DB") // DB_HOST, DB_USER…
	if err != nil {
		log.Fatal(err)
	}
	if err := postgres.RunMigrationsFS(ctx, cfg, migrations, "testdata/migrations"); err != nil {
		log.Fatal(err)
	}
	db, err := postgres.New(ctx, cfg, logs)
	if err != nil {
		log.Fatal(err)
	}

	mux := web.NewMux(logs)
	srv := web.NewServer(":8080", mux, logs)
	mux.HandleHTTP("GET /ready", srv.Ready(web.Check{Name: "db", Fn: db.Ping}))
	mux.Handle("GET /users", func(w http.ResponseWriter, r *http.Request) error {
		params, err := pagination.FromQuery(r.URL.Query())
		if err != nil {
			return err
		}
		page, err := Users{db}.Search(r.Context(), r.URL.Query().Get("q"), r.URL.Query().Get("sort"), params)
		if err != nil {
			return err
		}
		return web.JSON(w, http.StatusOK, page)
	})
	srv.OnClose("db", db.Close)
	if err := srv.Run(ctx); err != nil {
		log.Fatal(err)
	}
}
