package js

import (
	"strings"
	"testing"
)

// Annex B.3.2 considers declarations surrounding the block, including
// blocks deeper than the walker's local storage. Visiting a sibling at
// the same depth must discard all names collected for the first one.
func TestBlockFunctionScopes(t *testing.T) {
	re := New().Realm()
	for _, n := range []int{0, 2, 3, 4, 12, 120} {
		open, close := strings.Repeat("{", n), strings.Repeat("}", n)
		for _, tc := range []struct{ pre, body, ret, want string }{
			{"", "{function x(){return 42}}", "x()", "42"},
			{"", "{let x; {function x(){}}}", "typeof x", "undefined"},
			{"", "{let x; {function x(){}}}{ {function x(){return 7}}}", "x()", "7"},
			{"", "for(let x of [1]) {{function x(){}}}", "typeof x", "undefined"},
			{"", "try {throw {x:0}} catch({x}) {{function x(){}}}", "typeof x", "undefined"},
			{"", "switch(1){case 1:{function x(){}}break;case 2: let x;}", "typeof x", "undefined"},
			{"let x=5;", "{function x(){}}", "x", "5"},
			{"'use strict';", "{function x(){}}", "typeof x", "undefined"},
			{"'use strict';", "var {a:x}={a:6};", "x", "6"},
		} {
			src := "(function(){" + tc.pre + open + tc.body + close + "return " + tc.ret + "})()"
			if got := mustRun(t, re, src).String(); got != tc.want {
				t.Errorf("at depth %d with %s%s: got %q, want %q", n, tc.pre, tc.body, got, tc.want)
			}
		}
	}
}
