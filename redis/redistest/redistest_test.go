package redistest

import (
	"testing"

	goredis "github.com/redis/go-redis/v9"
)

func TestNew_Isolated(t *testing.T) {
	outer := New(t)
	client := goredis.NewClient(&goredis.Options{Addr: outer.Addr()})
	defer func() { _ = client.Close() }()
	set := func(c Conn) {
		if err := client.Set(t.Context(), c.KeyPrefix+":k", "v", 0).Err(); err != nil {
			t.Fatal(err)
		}
	}
	set(outer)
	var inner Conn
	t.Run("inner", func(t *testing.T) {
		inner = New(t)
		set(inner)
	})
	if inner.KeyPrefix == outer.KeyPrefix {
		t.Fatal("same prefix")
	}
	if n := client.Exists(t.Context(), inner.KeyPrefix+":k").Val(); n != 0 {
		t.Error("the keys of a test that ended must not exist")
	}
	if n := client.Exists(t.Context(), outer.KeyPrefix+":k").Val(); n != 1 {
		t.Error("the keys of another test must stay")
	}
}
