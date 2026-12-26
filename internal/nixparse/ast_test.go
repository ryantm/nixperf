package nixparse

import (
	"math"
	"testing"
)

func TestStaticString(t *testing.T) {
	cases := []struct {
		name   string
		src    string
		want   string
		wantOK bool
	}{
		{"plain", `"hello"`, "hello", true},
		{"empty", `""`, "", true},
		{"parenthesized", `(("foo"))`, "foo", true},
		{"indented", "''bar''", "bar", true},
		{"interpolated", `"hello ${x}"`, "", false},
		{"ident", `foo`, "", false},
		{"int", `42`, "", false},
		{"path", `./foo.nix`, "", false},
	}

	if s, ok := StaticString(nil); ok || s != "" {
		t.Fatalf("StaticString(nil) = (%q, %v), want (\"\", false)", s, ok)
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := ParseBytes("test.nix", []byte(tc.src))
			if len(f.Errors) > 0 {
				t.Fatalf("parse(%q) errors: %v", tc.src, f.Errors)
			}
			got, ok := StaticString(f.Root)
			if ok != tc.wantOK || got != tc.want {
				t.Errorf("StaticString(%q) = (%q, %v), want (%q, %v)", tc.src, got, ok, tc.want, tc.wantOK)
			}
		})
	}
}

func TestStaticInt(t *testing.T) {
	cases := []struct {
		name   string
		src    string
		want   int64
		wantOK bool
	}{
		{"zero", `0`, 0, true},
		{"positive", `42`, 42, true},
		{"parenthesized", `((123))`, 123, true},
		{"negative", `-7`, -7, true},
		{"neg_paren", `-(99)`, -99, true},
		{"paren_neg", `(-5)`, -5, true},
		{"max_int64", `9223372036854775807`, math.MaxInt64, true},
		{"min_int64", `-9223372036854775808`, math.MinInt64, true},
		{"overflow", `999999999999999999999999`, 0, false},
		{"float", `3.14`, 0, false},
		{"string", `"42"`, 0, false},
		{"ident", `n`, 0, false},
		{"neg_ident", `-n`, 0, false},
		{"binary", `1 + 2`, 0, false},
	}

	if v, ok := StaticInt(nil); ok || v != 0 {
		t.Fatalf("StaticInt(nil) = (%d, %v), want (0, false)", v, ok)
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := ParseBytes("test.nix", []byte(tc.src))
			if len(f.Errors) > 0 {
				t.Fatalf("parse(%q) errors: %v", tc.src, f.Errors)
			}
			got, ok := StaticInt(f.Root)
			if ok != tc.wantOK || got != tc.want {
				t.Errorf("StaticInt(%q) = (%d, %v), want (%d, %v)", tc.src, got, ok, tc.want, tc.wantOK)
			}
		})
	}
}
