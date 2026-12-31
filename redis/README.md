# redis

Caché sobre Redis con lecturas tipadas, grupos que se invalidan en una operación y ningún valor ni llave en errores, logs o trazas. Para sesiones de usuario está [`sessions`](../sessions/).

```go
cfg, err := redis.ConfigFromEnv("REDIS") // REDIS_HOST, REDIS_PASSWORD, REDIS_KEY_PREFIX…
cache, err := redis.New(ctx, cfg, log)

srv.OnClose("redis", cache.Close)
mux.HandleHTTP("GET /ready", srv.Ready(web.Check{Name: "redis", Fn: cache.Ping}))
```

Necesita Redis 6.2 o superior, de un solo nodo (sin Cluster). Los ejemplos completos están en [`example_test.go`](example_test.go).

## Leer o calcular

```go
user, err := redis.GetOrSet(ctx, cache, "user:"+id, func(ctx context.Context) (User, error) {
	return repo.Find(ctx, id)
}, redis.WithTTL(10*time.Minute), redis.WithJitter(0.1))
```

- Si muchas peticiones del mismo proceso buscan a la vez una llave que no está, la función corre una sola vez. Cada una recibe su propia copia.
- El `ctx` de la función se cancela cuando ya nadie espera el resultado, no cuando se va el primero.
- Un error de la función se devuelve tal cual y no se guarda.
- Si lo guardado no se puede leer como ese tipo, por ejemplo tras cambiar el struct, se calcula de nuevo y queda un `Warning`.
- Quien se une a un cálculo en curso usa el TTL y las opciones del que lo empezó: usa las mismas opciones siempre que uses la misma llave.
- Un fallo de Redis es un error, salvo con `WithSourceOnError`: entonces responde la función. Úsalo solo si la fuente aguanta todas las peticiones. Si Redis no rechaza la conexión sino que no contesta, primero se agotan los reintentos: varias veces `REDIS_READ_TIMEOUT`.
- **No lo llames dentro de una transacción de base de datos:** los demás recibirían, y Redis guardaría, datos sin confirmar.

## Leer y escribir

```go
err  := cache.Set(ctx, "otp:"+id, code, redis.WithTTL(5*time.Minute))
code, err := redis.Get[string](ctx, cache, "otp:"+id, redis.WithDeleteAfterGet()) // un solo uso
n, err := cache.Delete(ctx, "a", "b")       // cuántas había
n, err := cache.Increment(ctx, "visits", 1)
ok, err := cache.Exists(ctx, "a")
err  := cache.Expire(ctx, "a", time.Hour)
left, err := cache.TTL(ctx, "a")            // redis.NoExpiry si no vence
```

| Opción | Efecto |
|---|---|
| `WithTTL(d)` | Vence en `d`; sin ella, en 7 días. Menos de 1 ms es un error |
| `WithPersist()` | No vence |
| `WithKeepTTL()` | Conserva el vencimiento que ya tenía. Si la llave no existe, queda sin vencimiento |
| `WithNX()`, `WithXX()` | Escribe solo si no existe, o solo si existe. Si no se cumple: `ErrKeyNotSet` |
| `WithJitter(0.1)` | Resta al azar hasta el 10 % del TTL, para que no venzan todas a la vez |

Los textos y bytes se guardan como están; lo demás, como JSON.

| Error | Cuándo |
|---|---|
| `ErrKeyNotFound` | La llave no existe |
| `ErrKeyNotSet` | No se cumplió `WithNX` o `WithXX` |
| `ErrCorrupt` | Lo guardado no se puede leer como ese tipo |
| `ErrMaybeApplied` | Se perdió la respuesta y no se sabe si se aplicó. Ver abajo |
| `ErrBusy` | Todas las conexiones estuvieron ocupadas. `web` responde 503 |

**Si se pierde la respuesta:** `Increment`, `Publish`, `WithNX`, `WithXX`, `WithDeleteAfterGet` y `RunScript` no se repiten solos, porque contarían dos veces o darían una respuesta falsa: el error es `ErrMaybeApplied`. Lo demás se reintenta; por eso `Delete` puede decir que borró menos de lo que borró.

**`WithNX` como candado:** con un TTL sirve para no repetir un trabajo, no como garantía. Si el trabajo dura más que el TTL, otro puede empezar.

## Grupos

Un grupo reúne llaves que dejan de servir a la vez, por ejemplo todo lo leído de un cliente:

```go
g := cache.Group("client:" + id)
orders, err := redis.GetOrSet(ctx, g, "orders:page:1", loadOrders)

err = g.Invalidate(ctx) // cuesta lo mismo con 10 llaves que con un millón
```

- Invalida **después** del commit. Con `postgres`:

  ```go
  postgres.AfterCommit(ctx, func(ctx context.Context) { _ = cache.Group("client:" + id).Invalidate(ctx) })
  ```

  Si invalidas antes, otra petición puede volver a guardar el dato viejo.
- Con `GetOrSet`, un cálculo que empezó antes de invalidar no deja su dato viejo en la caché. `Group.Set` suelto no puede saberlo.
- Lo invalidado no se borra en ese momento: nadie lo encuentra y vence por su TTL. Por eso en un grupo todo vence y `WithPersist` es un error.
- Una llave está en un solo grupo.

## Conjuntos y mensajes

```go
err := cache.AddToSet(ctx, "roles:"+id, []string{"admin"}, redis.WithTTL(time.Hour))
ok, err := cache.ExistsInSet(ctx, "roles:"+id, "admin")
all, err := cache.GetSetMembers(ctx, "roles:"+id)
err = cache.RemoveFromSet(ctx, "roles:"+id, []string{"admin"})

err = cache.Publish(ctx, "orders", event)
sub := cache.Subscribe(ctx, "orders") // ciérrala con sub.Close()
```

Un mensaje publicado sin nadie escuchando se pierde: para entregas seguras está [`sqs`](../sqs/). El nombre del canal no lleva `KEY_PREFIX`.

## Límite de peticiones

[`ratelimit`](ratelimit/) cuenta entre todas las instancias y se usa con `web.RateLimit`:

```go
limiter, err := ratelimit.New(cache, "api", 100, time.Minute)
mux.Use(web.RateLimit(limiter, web.ByIP, log))
```

Si Redis falla, la petición pasa y queda un `Warning`.

## Configuración

| Variable (prefijo `REDIS`) | Por defecto |
|---|---|
| `REDIS_HOST` | Obligatoria |
| `REDIS_PORT` · `REDIS_DB` | `6379` · `0` |
| `REDIS_USERNAME` · `REDIS_PASSWORD` | Vacías |
| `REDIS_TLS` · `REDIS_TLS_SERVER_NAME` | `false` · el host |
| `REDIS_READ_TIMEOUT` · `REDIS_WRITE_TIMEOUT` | `3s` |
| `REDIS_CONNECT_TIMEOUT` | `5s` |
| `REDIS_POOL_SIZE` | 10 por CPU |
| `REDIS_KEY_PREFIX` | Vacía. Va delante de cada llave: `orders:tu-llave` |

Lo que no esté aquí se cambia con `WithClientOptions`. Para comandos que el paquete no cubre están `Client()` y `Key()`; para Lua, `RunScript`, o `RunRepeatable` si repetirlo da lo mismo.

## Pruebas

[`redistest`](redistest/) da a cada prueba un prefijo propio en un Redis real, y borra solo sus llaves:

```go
conn := redistest.New(t) // usa TEST_REDIS_ADDR
cache, err := redis.New(ctx, redis.Config{Host: conn.Host, Port: conn.Port, KeyPrefix: conn.KeyPrefix}, nil)
```

## Pasar de `cache/redis`

| Antes | Ahora |
|---|---|
| `go-utils/v2/cache/redis` | `go-utils/redis` |
| `redis.Cache` (interfaz) | `*redis.Cache`. Simula tu repositorio, o prueba con `redistest` |
| `cache.Get(ctx, key, &v)` | `v, err := redis.Get[T](ctx, cache, key)` |
| `cache.GetOrSet(ctx, key, &v, fn)` | `v, err := redis.GetOrSet(ctx, cache, key, fn)`; `fn` recibe un `ctx` y devuelve `T`. Que devuelva el tipo real, no `any` |
| `cache.Delete` devolvía `error` | Devuelve también cuántas había |
| `WithTTL(0)` guardaba para siempre | Es un error; usa `WithPersist()` |
| `TTL` devolvía `-2` y `-1` | `ErrKeyNotFound` y `redis.NoExpiry` |
| `Expire` sobre una llave ausente no avisaba | `ErrKeyNotFound` |
| `Close()` | `Close(ctx)` |
| `Config.Port` era texto | Es `int` |

Lo guardado con la 2.0.1 se sigue leyendo.
