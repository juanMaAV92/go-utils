# s3

Guarda, lee y copia objetos en Amazon S3, y firma URLs para que otros los suban o descarguen.

```go
cfg, err := s3.ConfigFromEnv("S3") // S3_REGION, S3_ENDPOINT
storage, err := s3.New(ctx, cfg, log)

_, err = storage.PutObject(ctx, s3.PutObjectRequest{Bucket: "docs", Key: "a.pdf", Body: file, ContentType: "application/pdf"})

obj, err := storage.GetObject(ctx, s3.GetObjectRequest{Bucket: "docs", Key: "a.pdf"})
if errors.Is(err, s3.ErrObjectNotFound) { … }
defer obj.Body.Close() // ctx debe seguir vivo hasta terminar de leer
```

`HeadObject` lee solo los datos del objeto y `DeleteObject` no falla si no existe. `storage.Client()` da acceso al SDK.

## URLs firmadas

```go
u, err := storage.PresignPutObject(ctx, s3.PresignPutRequest{Bucket: "docs", Key: "a.pdf", ContentType: "application/pdf"})
// u.URL, u.Headers, u.ExpiresAt
```

- **Quien la use debe enviar `u.Headers` tal cual**, o S3 rechaza la petición.
- Dura 5 minutos si no dices otra cosa y 7 días como máximo; más es un error. Si las credenciales del servicio vencen antes, como las de un rol, la URL también: `ExpiresAt` ya lo tiene en cuenta.
- Quien tenga la URL tiene el acceso. Al imprimir `u` no sale la firma, pero `u.URL` sí la lleva.

## Copiar

```go
_, err = storage.CopyObject(ctx, s3.CopyObjectRequest{
	SourceBucket: "tmp", SourceKey: "a.pdf",
	DestinationBucket: "docs", DestinationKey: "a.pdf",
	FailIfExists: true, // ErrObjectAlreadyExists en vez de reemplazar
})
```

La copia ocurre dentro de S3 y admite objetos de hasta 5 GB. Conserva los metadatos, salvo que pases `Replace`: entonces quedan solo los de `Replace`.

## Permisos de IAM

`s3:GetObject`, `s3:PutObject` y `s3:DeleteObject`, según lo que uses. Copiar pide leer el origen y escribir el destino; si el objeto tiene etiquetas, también `s3:GetObjectTagging` y `s3:PutObjectTagging`.

**Sin `s3:ListBucket`, S3 responde 403 y no 404 a un objeto que no existe**, y recibirás un error de acceso en lugar de `ErrObjectNotFound`.

## Pasar de `storage/s3`

| 2.0.1 | 0.8 |
|---|---|
| `storage/s3` | `s3` |
| `GetObject` de algo ausente devolvía el error del SDK | `ErrObjectNotFound` |
| Una URL de más de 7 días se recortaba en silencio | Es un error |
| Interfaz `Storage` | Es un struct: si la simulabas en pruebas, define la interfaz en tu código |
| — | `CopyObject`, `PresignedURL.Headers` y `Client()` |

Las variables de entorno no cambian.
