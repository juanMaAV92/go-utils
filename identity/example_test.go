package identity_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"

	"github.com/juanMaAV92/go-utils/identity"
	"github.com/juanMaAV92/go-utils/web"
)

func Example() {
	mux := web.NewMux(nil)
	mux.Handle("DELETE /users/{id}", func(w http.ResponseWriter, r *http.Request) error {
		fmt.Println(identity.GetUserCode(r.Context()), "deletes", r.PathValue("id"))
		return web.NoContent(w)
	}, identity.Middleware(identity.HeaderConfig{}), identity.RequireCapability("users:delete"))

	for _, permission := range []string{"users:read", "users:delete"} {
		r := httptest.NewRequest(http.MethodDelete, "/users/7", nil)
		r.Header.Set("X-User-Code", "ana") // the gateway sets them
		r.Header.Set("X-User-Permissions", permission)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		fmt.Println(w.Code)
	}
	// Output:
	// 403
	// ana deletes 7
	// 204
}
