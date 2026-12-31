# jwt

Firma y valida tokens con RSA (RS256), con varias llaves públicas a la vez para poder rotarlas.

```go
type Claims struct {
	jwt.RegisteredClaims
	Roles []string `json:"roles"`
}

tokens, err := jwt.New(privatePEM, publicPEM, "auth", jwt.WithKeyID("2027-01"), jwt.WithAudience("orders"))

text, err := tokens.GenerateToken(&Claims{RegisteredClaims: tokens.RegisteredClaims(time.Hour), Roles: roles})

claims, err := jwt.ValidateToken[Claims](tokens, text)
```

- Un servicio que solo valida no necesita la llave privada: pásala vacía.
- Se comprueban la firma, el algoritmo, las fechas y, si los configuraste, el emisor y la audiencia. Un token sin vencimiento no es válido.
- Si tus claims tienen `Validate() error`, también se llama.
- `ValidateTokenIgnoringExpiration` acepta un token vencido, y solo eso: es para renovarlo.

| Error | Cuándo |
|---|---|
| `ErrInvalid` | Cualquier token rechazado; incluye los dos siguientes |
| `ErrExpired` | Venció, pero lo demás es correcto |
| `ErrUnknownKey` | Lo firmó una llave que este servicio no conoce |

## Rotar una llave

Sin rechazar los tokens en uso, y esperando a que cada paso esté desplegado en todos los servicios:

1. **Aceptar la nueva.** Quienes validan la agregan: `jwt.WithPublicKeys(map[string]string{"2027-02": nuevaPública})`.
2. **Firmar con la nueva.** Quien firma pasa a `jwt.New(nuevaPrivada, nuevaPública, "auth", jwt.WithKeyID("2027-02"), …)`. Si también valida, conserva la vieja con `WithPublicKeys`.
3. **Retirar la vieja**, cuando haya vencido el último token que firmó.

**Si hoy no usas `WithKeyID`, agrégalo antes, con el mismo id, en quien firma y en quienes validan.** Un validador con llave principal y `WithPublicKeys` pero sin `WithKeyID` no arranca: rechazaría los tokens en uso. Los que no llevan `kid` se comprueban solo con la llave principal, así que espera a que venzan antes de retirarla.

## Pasar de `security/jwt`

| 2.0.1 | 0.8 |
|---|---|
| `security/jwt` | `jwt` |
| Llaves de menos de 2048 bits | Son un error, igual que un servicio sin ninguna llave |
| `ValidateTokenIgnoringExpiration` ignoraba también `nbf` y `Validate()` | Ignora solo el vencimiento |
| Errores solo con texto | `ErrInvalid`, `ErrExpired` y `ErrUnknownKey` |
| Una sola llave pública | Varias, con `WithPublicKeys`, y audiencia con `WithAudience` |
