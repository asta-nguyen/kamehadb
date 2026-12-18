package mysql

import (
	"testing"

	"github.com/asta-nguyen/kamehadb/dbcore/engines"
)

func TestDefaultKind(t *testing.T) {
	cases := []struct {
		maria bool
		extra string
		want  string
	}{
		{false, "", engines.DefaultLiteral},
		{false, "on update CURRENT_TIMESTAMP", engines.DefaultLiteral},
		{false, "DEFAULT_GENERATED", engines.DefaultExpression},
		{false, "DEFAULT_GENERATED on update CURRENT_TIMESTAMP", engines.DefaultExpression},
		{true, "", ""},
		{true, "DEFAULT_GENERATED", ""},
	}
	for _, tc := range cases {
		if got := defaultKind(tc.maria, tc.extra); got != tc.want {
			t.Errorf("defaultKind(%v, %q) = %q, want %q", tc.maria, tc.extra, got, tc.want)
		}
	}
}
