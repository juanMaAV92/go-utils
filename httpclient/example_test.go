package httpclient_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"time"

	"github.com/juanMaAV92/go-utils/httpclient"
)

type User struct {
	Name string `json:"name"`
}

func Example() {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/users/1" {
			http.NotFound(w, r)
			return
		}
		_, _ = fmt.Fprint(w, `{"name":"Ana"}`)
	}))
	defer server.Close()

	users := httpclient.New(nil, // or your logger
		httpclient.WithBaseURL(server.URL),
		httpclient.WithServiceName("users"),
		httpclient.WithTimeout(5*time.Second),
		httpclient.WithRetryCount(2),
	)
	user, err := httpclient.Call[User](context.Background(), users, http.MethodGet, "/users/1", nil)
	fmt.Println(user.Name, err)

	_, err = users.Get(context.Background(), "/users/2")
	if e, ok := errors.AsType[*httpclient.StatusError](err); ok {
		fmt.Println(e.StatusCode)
	}
	// Output:
	// Ana <nil>
	// 404
}
