package identity

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/juanMaAV92/go-utils/errors"
	"github.com/juanMaAV92/go-utils/httpclient"
	"github.com/juanMaAV92/go-utils/testutil"
)

// --- helpers ---

func ctxWithIdentity(perms, roles []string) context.Context {
	id := &Identity{
		UserCode:    "user-123",
		Email:       "user@example.com",
		Roles:       roles,
		Permissions: perms,
		Attributes:  map[string]string{},
	}
	return WithIdentity(context.Background(), id)
}

// --- HasPermission ---

func TestHasPermission_Match(t *testing.T) {
	ctx := ctxWithIdentity([]string{"users:read", "users:write"}, nil)
	if !HasPermission(ctx, "users:read") {
		t.Error("expected HasPermission to return true")
	}
}

func TestHasPermission_NoMatch(t *testing.T) {
	ctx := ctxWithIdentity([]string{"users:read"}, nil)
	if HasPermission(ctx, "users:delete") {
		t.Error("expected HasPermission to return false")
	}
}

func TestHasPermission_SuperAdmin(t *testing.T) {
	ctx := ctxWithIdentity([]string{"all:all"}, nil)
	if !HasPermission(ctx, "anything:at:all") {
		t.Error("superadmin should have all permissions")
	}
}

func TestHasPermission_NoIdentity(t *testing.T) {
	if HasPermission(context.Background(), "users:read") {
		t.Error("expected false when no identity in context")
	}
}

// --- HasAnyPermission ---

func TestHasAnyPermission_OneMatches(t *testing.T) {
	ctx := ctxWithIdentity([]string{"users:read"}, nil)
	if !HasAnyPermission(ctx, "events:read", "users:read") {
		t.Error("expected HasAnyPermission to return true")
	}
}

func TestHasAnyPermission_NoneMatch(t *testing.T) {
	ctx := ctxWithIdentity([]string{"users:read"}, nil)
	if HasAnyPermission(ctx, "events:read", "events:write") {
		t.Error("expected HasAnyPermission to return false")
	}
}

// --- HasRole ---

func TestHasRole_Match(t *testing.T) {
	ctx := ctxWithIdentity(nil, []string{"ADMIN", "EDITOR"})
	if !HasRole(ctx, "ADMIN") {
		t.Error("expected HasRole to return true")
	}
}

func TestHasRole_NoMatch(t *testing.T) {
	ctx := ctxWithIdentity(nil, []string{"EDITOR"})
	if HasRole(ctx, "ROOT") {
		t.Error("expected HasRole to return false")
	}
}

func TestHasRole_MultipleOneMatches(t *testing.T) {
	ctx := ctxWithIdentity(nil, []string{"ADMIN", "EDITOR"})
	if !HasRole(ctx, "ROOT", "ADMIN") {
		t.Error("expected HasRole to return true when one of many matches")
	}
}

func TestHasRole_EmptyCheck(t *testing.T) {
	ctx := ctxWithIdentity(nil, []string{"ADMIN"})
	if HasRole(ctx) {
		t.Error("expected HasRole to return false for empty roles check")
	}
}

func TestHasRole_NoIdentity(t *testing.T) {
	if HasRole(context.Background(), "ADMIN") {
		t.Error("expected false when no identity in context")
	}
}

// --- FilterPermissions ---

func TestFilterPermissions_WildcardSinglePattern(t *testing.T) {
	ctx := ctxWithIdentity([]string{"users:read", "users:write", "events:read"}, nil)
	result := FilterPermissions(ctx, "users:*")
	if len(result) != 2 {
		t.Fatalf("expected 2, got %d: %v", len(result), result)
	}
	if result[0] != "users:read" || result[1] != "users:write" {
		t.Errorf("unexpected result: %v", result)
	}
}

func TestFilterPermissions_MultiplePatterns(t *testing.T) {
	ctx := ctxWithIdentity([]string{"users:read", "events:write", "orders:read"}, nil)
	result := FilterPermissions(ctx, "users:*", "events:*")
	if len(result) != 2 {
		t.Fatalf("expected 2, got %d", len(result))
	}
}

func TestFilterPermissions_ExactMatch(t *testing.T) {
	ctx := ctxWithIdentity([]string{"users:read", "users:write"}, nil)
	result := FilterPermissions(ctx, "users:read")
	if len(result) != 1 || result[0] != "users:read" {
		t.Errorf("unexpected result: %v", result)
	}
}

func TestFilterPermissions_NoMatch(t *testing.T) {
	ctx := ctxWithIdentity([]string{"users:read"}, nil)
	result := FilterPermissions(ctx, "events:*")
	if result != nil {
		t.Errorf("expected nil, got %v", result)
	}
}

func TestFilterPermissions_SuperAdminNotForwardedWhenScoped(t *testing.T) {
	// Scoping must reduce blast radius: superadmin is not auto-forwarded, only
	// the concrete permissions that match the pattern.
	ctx := ctxWithIdentity([]string{"all:all", "users:read"}, nil)
	result := FilterPermissions(ctx, "users:*")
	if len(result) != 1 || result[0] != "users:read" {
		t.Errorf("expected only [users:read], got %v", result)
	}
}

func TestFilterPermissions_SuperAdminNoPatternMatch(t *testing.T) {
	// A superadmin with no concrete permission matching the pattern forwards
	// nothing — "all:all" must not leak past the scoping boundary.
	ctx := ctxWithIdentity([]string{"all:all", "users:read"}, nil)
	result := FilterPermissions(ctx, "events:*")
	if len(result) != 0 {
		t.Errorf("expected no permissions forwarded, got %v", result)
	}
}

func TestFilterPermissions_EmptyPermissions(t *testing.T) {
	ctx := ctxWithIdentity([]string{}, nil)
	if FilterPermissions(ctx, "users:*") != nil {
		t.Error("expected nil for empty permissions")
	}
}

// --- GetFilteredPermissionsString ---

func TestGetFilteredPermissionsString(t *testing.T) {
	ctx := ctxWithIdentity([]string{"all:all", "users:read", "users:write", "events:write"}, nil)
	got := GetFilteredPermissionsString(ctx, "users:*")
	want := "users:read,users:write"
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// --- GetAttribute ---

func TestGetAttribute(t *testing.T) {
	id := &Identity{
		UserCode:   "user-123",
		Attributes: map[string]string{"X-Tenant-ID": "acme"},
	}
	ctx := WithIdentity(context.Background(), id)
	if got := GetAttribute(ctx, "X-Tenant-ID"); got != "acme" {
		t.Errorf("got %q, want acme", got)
	}
}

func TestGetAttribute_Missing(t *testing.T) {
	id := &Identity{UserCode: "user-123", Attributes: map[string]string{}}
	ctx := WithIdentity(context.Background(), id)
	if got := GetAttribute(ctx, "X-Unknown"); got != "" {
		t.Errorf("expected empty string, got %q", got)
	}
}

func TestGetAttribute_NoIdentity(t *testing.T) {
	if got := GetAttribute(context.Background(), "X-Tenant-ID"); got != "" {
		t.Errorf("expected empty string, got %q", got)
	}
}

// --- Middleware ---

// serve sends a request with headers through mw and returns the response and the
// context that the handler received, nil if it did not run.
func serve(mw func(http.Handler) http.Handler, headers map[string]string) (*httptest.ResponseRecorder, context.Context) {
	var ctx context.Context
	h := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { ctx = r.Context() }))
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	for k, v := range headers {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w, ctx
}

func TestMiddleware_Success(t *testing.T) {
	w, ctx := serve(Middleware(HeaderConfig{}), map[string]string{
		"X-User-Code":        "user-123",
		"X-User-Email":       "user@example.com",
		"X-User-Roles":       "admin, editor",
		"X-User-Permissions": "users:read, ,users:write",
	})
	if w.Code != http.StatusOK || ctx == nil {
		t.Fatalf("got %d", w.Code)
	}
	id, _ := FromContext(ctx)
	want := &Identity{
		UserCode: "user-123", Email: "user@example.com", Roles: []string{"admin", "editor"},
		Permissions: []string{"users:read", "users:write"}, Attributes: map[string]string{},
	}
	if !reflect.DeepEqual(id, want) {
		t.Errorf("got %+v", id)
	}
}

func TestMiddleware_ErrorJSON(t *testing.T) {
	both := func(next http.Handler) http.Handler {
		return Middleware(HeaderConfig{})(RequireCapability("users:delete")(next))
	}
	for name, c := range map[string]struct {
		mw      func(http.Handler) http.Handler
		headers map[string]string
		status  int
		code    string
	}{
		"no user":                 {Middleware(HeaderConfig{}), nil, 401, errors.StatusUnauthorizedCode},
		"blank user":              {Middleware(HeaderConfig{}), map[string]string{"X-User-Code": "  "}, 401, errors.StatusUnauthorizedCode},
		"no permission":           {both, map[string]string{"X-User-Code": "u", "X-User-Permissions": "users:read"}, 403, errors.StatusForbiddenCode},
		"capability, no identity": {RequireCapability("users:delete"), nil, 403, errors.StatusForbiddenCode},
	} {
		t.Run(name, func(t *testing.T) {
			w, ctx := serve(c.mw, c.headers)
			if ctx != nil {
				t.Error("the handler must not run")
			}
			testutil.AssertStatus(t, w, c.status)
			testutil.AssertJSONField(t, w, "code", c.code)
		})
	}
}

func TestMiddleware_ExtraHeaders(t *testing.T) {
	_, ctx := serve(Middleware(HeaderConfig{Extra: []string{"X-Tenant-ID", "X-Region"}}),
		map[string]string{"X-User-Code": "user-123", "X-Tenant-ID": "acme", "X-Other": "x"})
	id, _ := FromContext(ctx)
	if !reflect.DeepEqual(id.Attributes, map[string]string{"X-Tenant-ID": "acme"}) {
		t.Errorf("got %v", id.Attributes)
	}
}

func TestGetAttribute_CaseInsensitive(t *testing.T) {
	_, ctx := serve(Middleware(HeaderConfig{Extra: []string{"x-tenant-id"}}), map[string]string{"X-User-Code": "u", "X-Tenant-ID": "acme"})
	for _, name := range []string{"x-tenant-id", "X-Tenant-ID", "X-Tenant-Id"} {
		if got := GetAttribute(ctx, name); got != "acme" {
			t.Errorf("%s: got %q", name, got)
		}
	}
}

func TestMiddleware_CustomHeaderNames(t *testing.T) {
	_, ctx := serve(Middleware(HeaderConfig{UserCode: "Authorization-ID", Roles: "X-Roles"}),
		map[string]string{"Authorization-ID": "user-abc", "X-Roles": "viewer"})
	if ctx == nil || GetUserCode(ctx) != "user-abc" || !HasRole(ctx, "viewer") {
		t.Error("the configured headers were not used")
	}
}

// --- RequireCapability ---

func TestRequireCapability(t *testing.T) {
	for _, permission := range []string{"users:delete", "all:all"} {
		mw := func(next http.Handler) http.Handler {
			return Middleware(HeaderConfig{})(RequireCapability("users:delete")(next))
		}
		if w, ctx := serve(mw, map[string]string{"X-User-Code": "u", "X-User-Permissions": permission}); ctx == nil {
			t.Errorf("%s: got %d", permission, w.Code)
		}
	}
}

// --- ToRequestOptions ---

// forwarded returns the X- headers that another service receives.
func forwarded(t *testing.T, ctx context.Context, patterns ...string) map[string]string {
	t.Helper()
	got := map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		for k, v := range r.Header {
			if strings.HasPrefix(k, "X-") {
				got[k] = v[0]
			}
		}
	}))
	defer srv.Close()
	if _, err := httpclient.New(nil).Get(context.WithoutCancel(ctx), srv.URL, ToRequestOptions(ctx, patterns...)...); err != nil {
		t.Fatal(err)
	}
	return got
}

func TestToRequestOptions(t *testing.T) {
	_, ctx := serve(Middleware(HeaderConfig{UserCode: "X-Who", Extra: []string{"X-Tenant-ID"}}), map[string]string{
		"X-Who": "u", "X-User-Email": "a@x.com", "X-User-Roles": "admin,editor", "X-User-Permissions": "orders:read,users:read", "X-Tenant-ID": "acme",
	})
	want := map[string]string{
		"X-Who": "u", "X-User-Email": "a@x.com", "X-User-Roles": "admin,editor", "X-User-Permissions": "orders:read,users:read", "X-Tenant-Id": "acme",
	}
	if got := forwarded(t, ctx); !reflect.DeepEqual(got, want) {
		t.Errorf("got %v", got)
	}
	want["X-User-Permissions"] = "orders:read"
	if got := forwarded(t, ctx, "orders:*"); !reflect.DeepEqual(got, want) {
		t.Errorf("got %v", got)
	}
	if ToRequestOptions(context.Background()) != nil {
		t.Error("without identity there is nothing to forward")
	}
}

func TestToRequestOptions_SkipsEmpty(t *testing.T) {
	ctx := WithIdentity(context.Background(), &Identity{UserCode: "u"})
	if got := forwarded(t, ctx); !reflect.DeepEqual(got, map[string]string{"X-User-Code": "u"}) {
		t.Errorf("got %v", got)
	}
}

func TestGetters(t *testing.T) {
	ctx := WithIdentity(context.Background(), &Identity{UserCode: "u", Email: "a@x.com", Roles: []string{"r1", "r2"}, Permissions: []string{"p1", "p2"}})
	if GetUserCode(ctx) != "u" || GetEmail(ctx) != "a@x.com" || GetRolesString(ctx) != "r1,r2" || GetPermissionsString(ctx) != "p1,p2" || len(GetRoles(ctx)) != 2 || len(GetPermissions(ctx)) != 2 {
		t.Error("a getter does not match the identity")
	}
	ctx = context.Background()
	if GetUserCode(ctx)+GetEmail(ctx)+GetRolesString(ctx)+GetPermissionsString(ctx) != "" || GetRoles(ctx) != nil || GetPermissions(ctx) != nil {
		t.Error("without identity everything is empty")
	}
}
