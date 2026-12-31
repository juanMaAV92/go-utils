package pointers

import "testing"

func TestValue(t *testing.T) {
	n := 99
	if got := Value(&n); got != 99 {
		t.Errorf("Value(&99) = %d, want 99", got)
	}
	if got := Value[int](nil); got != 0 {
		t.Errorf("Value[int](nil) = %d, want 0", got)
	}
	if got := Value[string](nil); got != "" {
		t.Errorf("Value[string](nil) = %q, want \"\"", got)
	}
}

func TestFirstNonNil(t *testing.T) {
	cases := []struct {
		name   string
		inputs []*int
		want   *int
	}{
		{"all nil", []*int{nil, nil}, nil},
		{"first non-nil", []*int{new(1), nil}, new(1)},
		{"second non-nil", []*int{nil, new(2)}, new(2)},
		{"multiple non-nil returns first", []*int{new(1), new(2)}, new(1)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := FirstNonNil(c.inputs...)
			if c.want == nil && got != nil {
				t.Errorf("want nil, got %d", *got)
			} else if c.want != nil && (got == nil || *got != *c.want) {
				t.Errorf("got %v, want %d", got, *c.want)
			}
		})
	}
}

func TestFirstNonNilOrEmptyString(t *testing.T) {
	cases := []struct {
		name   string
		inputs []*string
		want   *string
	}{
		{"all nil", []*string{nil, nil}, nil},
		{"all empty", []*string{new(""), new("")}, nil},
		{"first non-empty", []*string{new("a"), new("b")}, new("a")},
		{"skip empty then non-empty", []*string{new(""), nil, new("x")}, new("x")},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := FirstNonNilOrEmptyString(c.inputs...)
			if c.want == nil && got != nil {
				t.Errorf("want nil, got %q", *got)
			} else if c.want != nil && (got == nil || *got != *c.want) {
				t.Errorf("got %v, want %q", got, *c.want)
			}
		})
	}
}

func TestStringPtr(t *testing.T) {
	if StringPtr("") != nil {
		t.Error("StringPtr(\"\") should be nil")
	}
	p := StringPtr("val")
	if p == nil || *p != "val" {
		t.Errorf("StringPtr(\"val\") = %v, want \"val\"", p)
	}
}

func TestStringValue(t *testing.T) {
	if StringValue(nil) != "" {
		t.Error("StringValue(nil) should be \"\"")
	}
	s := "hello"
	if StringValue(&s) != "hello" {
		t.Error("StringValue(&\"hello\") should be \"hello\"")
	}
}
