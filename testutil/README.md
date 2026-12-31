# testutil

Ayudas para probar cualquier `http.Handler`.

```go
req := testutil.NewRequest(http.MethodPost, "/items", map[string]string{"name": "widget"})
rec := httptest.NewRecorder()
handler.ServeHTTP(rec, req)

testutil.AssertStatus(t, rec, http.StatusCreated)
testutil.AssertJSONField(t, rec, "id", "item-1")
```

| Función | Hace |
|---|---|
| `NewRequest(method, url, body)` | Petición con `Content-Type: application/json`. `body` puede ser texto, bytes, `nil` o un valor que se convierte a JSON |
| `AssertStatus(t, rec, status)` | Falla si el estado es otro, y muestra el cuerpo |
| `AssertJSONField(t, rec, key, want)` | Compara un campo de texto del primer nivel |
| `DecodeJSON(t, rec, &v)` | Decodifica el cuerpo |
| `MustJSON(v)` | JSON como texto; hace `panic` si no se puede. Solo para preparar pruebas |
