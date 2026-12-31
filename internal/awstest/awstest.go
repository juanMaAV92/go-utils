// Package awstest gives the tests a local AWS.
package awstest

import (
	"crypto/rand"
	"net"
	"os"
	"strings"
	"testing"
)

// EnvEndpoint is the variable with the address of the local AWS.
const EnvEndpoint = "TEST_AWS_ENDPOINT"

// Main runs the tests of a package with made up credentials, so that they can never use
// the ones of the machine. Call it from TestMain.
func Main(m *testing.M) {
	for key, value := range map[string]string{
		"AWS_ACCESS_KEY_ID": "test", "AWS_SECRET_ACCESS_KEY": "test", "AWS_SESSION_TOKEN": "", "AWS_PROFILE": "",
		"AWS_CONFIG_FILE": os.DevNull, "AWS_SHARED_CREDENTIALS_FILE": os.DevNull, "AWS_EC2_METADATA_DISABLED": "true",
	} {
		if err := os.Setenv(key, value); err != nil {
			panic(err)
		}
	}
	os.Exit(m.Run())
}

type outcome int

const (
	use outcome = iota
	skip
	fail
)

func decide(address, ci string) outcome {
	switch {
	case address != "":
		return use
	case ci != "":
		return fail
	}
	return skip
}

// Endpoint returns the address of the local AWS. Without EnvEndpoint it skips the test,
// or fails it if CI is set.
func Endpoint(t testing.TB) string {
	t.Helper()
	address := os.Getenv(EnvEndpoint)
	switch decide(address, os.Getenv("CI")) {
	case skip:
		t.Skipf("awstest: %s is not set", EnvEndpoint)
	case fail:
		t.Fatalf("awstest: %s is not set", EnvEndpoint)
	}
	return address
}

// Name returns a name that nothing else has, valid for a queue, a topic or a bucket.
func Name(testing.TB) string { return "test-" + strings.ToLower(rand.Text()) }

// Silent returns the address of a server that accepts connections and never answers.
func Silent(t testing.TB) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			t.Cleanup(func() { _ = conn.Close() })
		}
	}()
	return "http://" + l.Addr().String()
}
