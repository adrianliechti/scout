package js

import (
	"strings"
	"testing"
)

func TestCodeGeneration(t *testing.T) {
	r := New()
	var asked []string
	allow := true
	r.SetCodeGeneration(func(re *Realm, src string) error {
		if re != r.Realm() {
			t.Error("asked for another realm")
		}
		asked = append(asked, src)
		if !allow {
			return EvalError("no code from strings")
		}
		return nil
	})
	run := func(src string) string {
		v, err := r.RunScript("", src)
		if err != nil {
			t.Fatalf("%s: %v", src, err)
		}
		return v.String()
	}
	const all = `
		const out = [];
		const e = eval;
		for (const f of [
			() => { let x = 1; return eval("x + 1"); },
			() => e("1 + 2"),
			() => new Function("a", "return a")(4),
			() => typeof (async function () {}).constructor("return 1"),
			() => typeof (function* () {}).constructor("yield 1"),
			() => eval(5),
		]) {
			try { out.push(String(f())); } catch (err) { out.push(err instanceof EvalError ? err.message : String(err)); }
		}
		out.join();`
	if got := run("{" + all + "}"); got != "2,3,4,function,function,5" {
		t.Errorf("allowed: %s", got)
	}
	if len(asked) != 5 || asked[0] != "x + 1" || !strings.Contains(asked[2], "return a") {
		t.Errorf("asked about %q", asked)
	}
	allow = false
	no := "no code from strings"
	// (code that ran before, too, though it is compiled already)
	if got := run("{" + all + "}"); got != strings.Repeat(no+",", 5)+"5" {
		t.Errorf("refused: %s", got)
	}
	r.SetCodeGeneration(nil)
	if got := run("{" + all + "}"); got != "2,3,4,function,function,5" {
		t.Errorf("without a hook: %s", got)
	}
}
