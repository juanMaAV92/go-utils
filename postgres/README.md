# postgres

SQL explícito sobre [pgx](https://github.com/jackc/pgx), con resultados tipados, transacciones que cruzan repositorios y ningún dato de una consulta en errores, logs ni trazas.

```go
cfg, err := postgres.ConfigFromEnv("DB") // DB_HOST, DB_USER, DB_PASSWORD, DB_NAME…
db, err := postgres.New(ctx, cfg, log)

srv.OnClose("db", db.Close)
mux.HandleHTTP("GET /ready", srv.Ready(web.Check{Name: "db", Fn: db.Ping}))
```

Hay un servicio completo en [`example_test.go`](example_test.go).

## Leer

```go
user, err  := postgres.One[User](ctx, db, `SELECT id, name FROM users WHERE id = $1`, id)
users, err := postgres.Many[User](ctx, db, `SELECT id, name FROM users WHERE id = ANY($1)`, ids)
names, err := postgres.Many[string](ctx, db, `SELECT name FROM users`)
n, err     := postgres.Count(ctx, db, `SELECT count(*) FROM users u JOIN roles r ON r.user_id = u.id`)
```

- `One` devuelve `ErrNotFound` si no hay filas y `ErrTooManyRows` si hay más de una. Si cualquiera sirve, agrega `LIMIT 1`.
- `Many` sin filas devuelve una lista vacía, que en JSON es `[]`.
- El tipo es un struct con tags `db`, o un solo valor (`int64`, `string`, `time.Time`, `uuid.UUID`…). Columnas y campos deben coincidir exactamente, así que escribe las columnas y no `SELECT *`: agregar una a la tabla haría fallar las réplicas que siguen con la versión anterior.
- Una columna que puede ser `NULL` se lee en un puntero. Una `jsonb` se lee directamente en un struct, un mapa o una lista.

## Escribir

```go
type User struct {
	ID        int64      `db:"id,omitzero"`
	Name      string     `db:"name"`
	CreatedAt time.Time  `db:"created_at,omitzero"`
	UpdatedAt time.Time  `db:"updated_at,autoupdate"`
	DeletedAt *time.Time `db:"deleted_at,softdelete"`
}

var Users = postgres.NewTable[User]("users") // una vez; panic si los tags están mal

err    := Users.Insert(ctx, db, &user)       // llena ID, CreatedAt…
err    := Users.InsertMany(ctx, db, users)   // por lotes, todo o nada; también los llena
n, err := Users.CopyFrom(ctx, db, users)     // lo más rápido; no los llena
n, err := Users.Update(ctx, db, postgres.Set{"name": "Ana"}, postgres.Where("id = ?", id))
n, err := Users.SoftDelete(ctx, db, postgres.Where("id = ?", id))
n, err := Users.Delete(ctx, db, postgres.Where("id = ?", id)) // borra de verdad
n, err := postgres.Exec(ctx, db, `UPDATE ...`, args...)       // cualquier otra cosa
```

| Opción del tag | Efecto |
|---|---|
| `omitzero` | Si el campo está en cero, `Insert` usa el `DEFAULT` de la columna |
| `autoupdate` | Como `omitzero`, y además `Update` la pone en `now()` |
| `softdelete` | `SoftDelete` la pone en `now()`; `Update` y `SoftDelete` ignoran las filas que ya la tienen |
| `readonly` | Nunca se escribe, como una columna generada |
| `db:"-"` | No es una columna |

- `Set` guarda los valores tal cual, también cero y `nil`. Un cálculo se escribe con `Expr`: `Set{"version": postgres.Expr("version + 1")}`.
- Sin condición, `Update`, `Delete` y `SoftDelete` devuelven `ErrNoCondition`. Para todas las filas, a propósito: `Where("true")`.
- En `Where`, `Expr` y `Filter` cada `?` es un argumento, y `??` es el signo de los operadores de `jsonb`. En el resto del SQL se usa `$1`.
- Si una columna puede quedar en `NULL`, su campo debe ser un puntero. Con un `string`, `Insert` guarda la fila y después falla al leerla; el error lo dice.

## Transacciones entre repositorios

```go
err := db.Tx(ctx, func(ctx context.Context) error {
	if err := users.Create(ctx, &user); err != nil {
		return err
	}
	if err := roles.Assign(ctx, user.ID, "member"); err != nil {
		return err // también se deshace el usuario
	}
	return postgres.AfterCommit(ctx, func(ctx context.Context) { cache.Forget(ctx, user.ID) })
})
```

La transacción viaja en el `ctx`: los repositorios la usan sin saberlo. Un error, un `panic` o la cancelación deshacen todo. El servicio solo necesita una interfaz con el método `Tx`, fácil de reemplazar en sus pruebas.

- **`Tx` dentro de `Tx`** es un savepoint: si falla, se deshace solo lo suyo. Sirve para seguir después de un error esperado, como un duplicado.
- **Un error de Postgres ignorado**, como un duplicado, no pasa inadvertido: Postgres anula la transacción desde ese fallo, y `Tx` lo devuelve aunque la función devuelva `nil`. Un error que no viene de Postgres (`ErrNotFound`, un argumento o un `NULL` que no cabe en su campo) no anula nada: devuélvelo si no quieres seguir.
- **`AfterCommit`** corre solo si se confirmó, con la conexión ya libre. No queda guardado en ninguna parte: si el proceso muere justo después de confirmar, se pierde.
- **`LockTx(ctx, claves...)`** hace esperar a otra transacción con la misma clave, para lo que aún no tiene una fila que bloquear. Pide todas las claves en una sola llamada.
- **Opciones:** `Isolation(...)`, `ReadOnly()` y `RetryConflicts(n)`, que repite la función completa si choca con otra transacción. El choque dura hasta que el `COMMIT` de la otra llega al disco: con 5 intentos se espera como mucho unos 150 ms, así que pide más si el disco es lento.
- Con transacciones de **dos bases** anidadas, cada `DB` usa la suya. `AfterCommit`, `LockTx` e `InTx` se refieren a la más interna.

Usa siempre el `ctx` que recibe la función y no lo compartas entre goroutines. Con el `ctx` de afuera, la consulta queda fuera de la transacción.

## Listas con filtros

```go
filter := postgres.NewFilter().
	And("deleted_at IS NULL").
	AndIf(text != "", "name ILIKE ?", postgres.Contains(text)).
	Sort(sort, map[string]string{"name": "name", "date": "created_at"}). // "name" o "-date", del cliente
	OrderBy("id").
	Page(params)
page, err := postgres.Paginate[User](ctx, db, filter, `SELECT id, name, email FROM users`)
```

- `Sort` solo acepta los nombres del mapa; cualquier otro es un 400. El texto del usuario nunca llega al SQL.
- Termina el orden en una columna única. Si no, una fila puede repetirse o faltar entre páginas.
- La consulta base va sin `WHERE`, `GROUP BY` ni `ORDER BY` propios. Si los necesita: `SELECT * FROM (...) AS t`.
- `filter.Build(base, args...)` devuelve el SQL y los argumentos, para usarlos con `Many`.

**Relaciones:** una segunda consulta con `= ANY($1)`, y `GroupBy` para repartir las filas.

```go
pets, err := postgres.Many[Pet](ctx, db, `SELECT id, owner_id, name FROM pets WHERE owner_id = ANY($1)`, ownerIDs)
byOwner := postgres.GroupBy(pets, func(p Pet) int64 { return p.OwnerID })
```

## Errores

| Error | Cuándo | Log |
|---|---|---|
| `ErrNotFound`, `ErrTooManyRows` | `One` | El primero no se registra |
| `ErrDuplicateRecord` | Restricción única | `Warning` |
| `ErrConstraintViolation` | `CHECK`, `NOT NULL` o exclusión | `Warning` |
| `ErrInvalidReference` | Llave foránea | `Warning` |
| `ErrBusy` | No hubo conexión en `ACQUIRE_TIMEOUT`: todas ocupadas, o el servidor no responde. `web` responde 503 | Solo el de `web` |
| `ErrTxEnded`, `ErrNoTx` | Un `ctx` cuya transacción terminó, o sin transacción | `Error`, si era una consulta |
| `*postgres.Error` | Todo lo que responde Postgres: `Code`, `Constraint`, `Table`, `Column` | Según el caso |

Se comparan con `errors.Is` y `errors.AsType`. `ErrNotFound` no se convierte solo en un 404: eso lo decide tu servicio.

**Ningún texto lleva datos de la consulta**, ni siquiera cuando Postgres o pgx los incluyen. Si Postgres cita un nombre que no está en tu SQL, o el mensaje es de un `RAISE` propio, solo se muestra el código. El original está en la causa (`*pgconn.PgError`): no lo registres. El SQL sí se registra, así que nunca escribas valores dentro de él.

Las trazas llevan el SQL con sus marcadores. Las consultas que pasan de `SLOW_QUERY` dejan una línea `Warning`.

## Migraciones

```go
err := postgres.RunMigrations(ctx, cfg, "file:///app/migrations")

//go:embed migrations/*.sql
var files embed.FS
err := postgres.RunMigrationsFS(ctx, cfg, files, "migrations")
```

Archivos y tabla `schema_migrations` de [golang-migrate](https://github.com/golang-migrate/migrate). Varias réplicas pueden arrancar a la vez: una migra y las demás esperan. Si una migración falla, su versión queda marcada `dirty` y no corre nada más hasta que alguien revise la base y corrija esa fila.

## Configuración

| Variable | Por defecto | |
|---|---|---|
| `HOST`, `USER`, `PASSWORD`, `NAME` | — | Obligatorias |
| `PORT` | 5432 | |
| `SSLMODE` | `require` | Cifra, pero no comprueba el certificado; para eso, `verify-full` |
| `MAX_POOL_SIZE` | 10 | |
| `MIN_CONNS` | 0 | Conexiones siempre abiertas |
| `MAX_LIFE_TIME`, `MAX_IDLE_TIME` | 5 min | |
| `CONNECT_TIMEOUT`, `ACQUIRE_TIMEOUT` | 5 s | |
| `SLOW_QUERY` | 200 ms | 0 lo apaga |

Lo demás se ajusta con `WithPoolConfig`, que también reciben las migraciones (por ejemplo, para un certificado propio). `db.Pool()` da acceso directo a pgx; no participa en la transacción del `ctx`.

## Probar

[`pgtest`](pgtest/) da a cada prueba una base vacía y la borra al final:

```go
c := pgtest.New(t)
db, err := postgres.New(ctx, postgres.Config{Host: c.Host, Port: c.Port, User: c.User, Password: c.Password, Name: c.Database, SSLMode: "disable"}, nil)
```

`TEST_POSTGRES_DSN` dice dónde está el servidor. Sin ella la prueba se omite; con `CI` definida, falla. En este repo, `scripts/test-db.sh go test ./...` levanta uno temporal con Docker.

## Pasar de `database/postgresql` (GORM)

> **Dos cambios que no dan error al compilar ni al correr:**
> - **Leer ya no esconde las filas con borrado lógico.** Agrega `deleted_at IS NULL` a cada `SELECT`.
> - **`Delete` siempre borra de verdad.** Donde el modelo tenía `gorm.DeletedAt`, usa `SoftDelete`.

| Antes | Ahora |
|---|---|
| `Create` | `Table.Insert` |
| `CreateMany` | `Table.InsertMany` o `Table.CopyFrom` |
| `Find` | `One`. Si no hay fila, `ErrNotFound`; si hay más de una, error |
| `FindMany` | `Many`, o `Paginate` con un `Filter` |
| `QueryOptions.Preloads` | Segunda consulta y `GroupBy` |
| `QueryOptions.Joins` | El `JOIN` en el SQL |
| `UpdateWhere` | `Table.Update` |
| `WithTransaction(ctx, func(tx) …)` | `db.Tx(ctx, func(ctx) …)` |
| `QueryResult` | `Update`, `Delete` y `Exec` devuelven cuántas filas |
| Fechas puestas por GORM | `DEFAULT now()` en la columna, con `omitzero` o `autoupdate` |
| Simular la interfaz `Database` | Simular el repositorio; probar el repositorio con `pgtest` |
| `MAX_IDLE_CONNS` | `MAX_IDLE_TIME` y `MIN_CONNS` |
| `Verbose` | `SLOW_QUERY`, activo por defecto |
| `Port` como `string` | `int` |
