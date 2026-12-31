package s3

import "testing"

// The local AWS does not read a plus sign as a space, as S3 does.
func TestCopySource(t *testing.T) {
	if got := copySource("b", "a b/ñ+1%.txt"); got != "b/a%20b/%C3%B1%2B1%25.txt" {
		t.Errorf("got %s", got)
	}
}
