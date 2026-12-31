# echotest

Ayudas para pruebas por tabla de handlers de [Echo](https://echo.labstack.com/). Para cualquier otro handler usa [`testutil`](../../../testutil/).

## Uso

```go
import (
    "net/http"
    "testing"

    "github.com/labstack/echo/v4"
    "github.com/juanMaAV92/go-utils/web/echoadapter/echotest"
)

func TestCreateOrder(t *testing.T) {
    e := echo.New()

    tests := []echotest.Case{
        {
            Name: "success",
            Request: echotest.Request{
                Method: http.MethodPost,
                Url:    "/orders",
                Header: map[string]string{"X-User-Code": "user-123"},
            },
            RequestBody: map[string]any{"product_id": "abc"},
            Response:    echotest.ExpectedResponse{Status: http.StatusCreated},
        },
        {
            Name: "missing body",
            Request: echotest.Request{
                Method: http.MethodPost,
                Url:    "/orders",
            },
            Response: echotest.ExpectedResponse{Status: http.StatusBadRequest},
        },
    }

    for _, tc := range tests {
        t.Run(tc.Name, func(t *testing.T) {
            ctx, rec := echotest.PrepareContext(e, tc)
            _ = createOrderHandler(ctx)
            if rec.Code != tc.Response.Status {
                t.Errorf("got %d, want %d", rec.Code, tc.Response.Status)
            }
        })
    }
}
```

### Parámetros de ruta y de query

```go
echotest.Case{
    Request: echotest.Request{
        Method: http.MethodGet,
        Url:    "/users/123",
        PathParam:  []echotest.Param{{Name: "id", Value: "123"}},
        QueryParam: []echotest.Param{{Name: "include", Value: "roles"}},
    },
}
```

### Otras ayudas

```go
// JSON como *string; nil si no se puede convertir.
s := echotest.ToJSONString(myStruct)

// Una *http.Request con Content-Type: application/json.
req := echotest.NewRequest(http.MethodPost, "/items", myBody)
```
