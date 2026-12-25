package js

import "testing"

func TestRegExpFastPaths(t *testing.T) {
	cases := []struct{ src, want string }{
		{`var re = /./duy; re.lastIndex=1; var m=re.exec("😀"); [m.index, m[0].length, m.indices[0], re.lastIndex].join()`, "0,2,0,2,2"},
		{`var re = /./y; re.lastIndex=1; [re.exec("😀").index, re.lastIndex].join()`, "1,2"},
		{`var re = /$/g; re.lastIndex = 1.75; [re.test("x"), re.lastIndex].join()`, "true,1"},
		{`var re = /a/; re.lastIndex = {valueOf(){re.compile("b","g");return 0}}; [re.test("b"), re.lastIndex].join()`, "true,1"},
		{`/^[\q{sk}--\q{ſK}]$/iv.test("sk")`, "false"},
		{`/^[\q{sk|xx}&&\q{ſK|yy}]$/iv.test("Sk")`, "true"},
		{`/^(.)x\1/u.test("\uD800x\uD800\uDC00")`, "false"},
		{`/^(.)x\1/iu.test("\u{10400}x\u{10428}")`, "true"},
		{`/(?<=\1x(.))$/u.test("\uD800\uDC00x\uDC00")`, "false"},
		{`new RegExp("a\\\nb[/]/c").source`, "a\\nb[/]\\/c"},
		{`"aXbXc".replace(/X/g, "-")`, "a-b-c"},
		{`"abc".replace(/x*/g, "-")`, "-a-b-c-"},
		{`"\u{1F600}\u{1F600}".replace(/(?:)/gu, "-")`, "-\U0001F600-\U0001F600-"},
		{`"\u{1F600}".replace(/(?:)/g, "-").length`, "5"},
		{`"john smith".replace(/(\w+)\s(\w+)/, "$2, $1")`, "smith, john"},
		{`"x".replace(/(?<a>x)/, "[$<a>$&$$$'$\u0060]")`, "[xx$]"},
		{`"2020-01-02".replace(/(?<y>\d+)-(?<m>\d+)-(?<d>\d+)/, (...a) => JSON.stringify(a[a.length-1]))`, `{"y":"2020","m":"01","d":"02"}`},
		{`"abc".replace(/b/, (m, p, s) => m + p + s)`, "ab1abcc"},
		{`var re = /a/y; re.lastIndex = 1; ["aa".replace(re, "b"), re.lastIndex].join()`, "ab,2"},
		{`var re = /a/y; re.lastIndex = 1; ["ba".replace(re, "b"), re.lastIndex].join()`, "bb,2"},
		{`var re = /a/y; ["ba".replace(re, "c"), re.lastIndex].join()`, "ba,0"},
		{`var re = /a/g; re.lastIndex = 5; ["aa".replace(re, "b"), re.lastIndex].join()`, "bb,0"},
		{`var re = /a/; re.lastIndex = 5; ["aa".replace(re, "b"), re.lastIndex].join()`, "ba,5"},
		{`var re = /a/g; re.test("aa"); var i1 = re.lastIndex; re.test("aa"); var i2 = re.lastIndex; re.test("aa"); [i1, i2, re.lastIndex].join()`, "1,2,0"},
		{`var re = /a/g; re.lastIndex = 7; [re.test("aaa"), re.lastIndex].join()`, "false,0"},
		{`var re = /a/; re.lastIndex = 7; [re.test("aaa"), re.lastIndex].join()`, "true,7"},
		{`var re = /a/g; re.lastIndex = {valueOf() { return 1 }}; [re.test("ab"), re.lastIndex].join()`, "false,0"},
		{`"a, b,c ,d".split(/\s*,\s*/).join("|")`, "a|b|c|d"},
		{`"a1b2c".split(/(\d)/).join("|")`, "a|1|b|2|c"},
		{`"a1b2c".split(/(\d)/, 2).join("|")`, "a|1"},
		{`"abc".split(/(?:)/).join("|")`, "a|b|c"},
		{`"".split(/x/).length + "," + "".split(/(?:)/).length`, "1,0"},
		{`"\u{1F600}x".split(/(?:)/u).length`, "2"},
		{`"\u{1F600}x".split(/(?:)/).length`, "3"},
		{`"ab".split(/a|(z)/).map(String).join("|")`, "|undefined|b"},
		{`"aaa".match(/a*?/g).join("|")`, "|||"},
		{`"aXbX".match(/X/g).join()`, "X,X"},
		{`"ab".match(/x/g)`, "null"},
		{`var re = /a/g; re.lastIndex = 3; "aa".match(re).length + "," + re.lastIndex`, "2,0"},
		{`"abc".match(/b/).index`, "1"},
		// modified objects take the generic paths
		{`var re = /a/g; re.exec = function () { return null }; "aa".replace(re, "b")`, "aa"},
		{`var re = /b/g; Object.defineProperty(re, "flags", {value: ""}); "bb".replace(re, "x") + re.lastIndex`, "xb1"},
		{`class R extends RegExp { exec(s) { return super.exec(s) } }; "aa".replace(new R("a", "g"), "b")`, "bb"},
		{`var saved = RegExp.prototype.exec; RegExp.prototype.exec = function () { return null }; var r = /a/.test("a"); RegExp.prototype.exec = saved; r`, "false"},
		{`var calls = 0; var desc = Object.getOwnPropertyDescriptor(RegExp.prototype, "global"); Object.defineProperty(RegExp.prototype, "global", {get() { calls++; return desc.get.call(this) }, configurable: true}); "aa".replace(/a/g, "b"); Object.defineProperty(RegExp.prototype, "global", desc); calls > 0`, "true"},
		{`var sp = Object.getOwnPropertyDescriptor(RegExp, Symbol.species); var used = false; Object.defineProperty(RegExp, Symbol.species, {get() { used = true; return RegExp }, configurable: true}); "a,b".split(/,/); Object.defineProperty(RegExp, Symbol.species, sp); used`, "true"},
		{`"The Quick".replace(/\b(\w)(\w*)/g, (m, a, b) => a.toLowerCase() + b.toUpperCase())`, "tHE qUICK"},
		{`"x".replace(/x/, function () { return arguments.length })`, "3"},
		{`var kept; "ab".replace(/(a)/, function (...r) { kept = r; return "" }); "c".replace(/(c)/, function () { return "" }); kept.join()`, "a,a,0,ab"},
	}
	r := New()
	re := r.Realm()
	for _, c := range cases {
		got := mustRun(t, re, c.src).String()
		if got != c.want {
			t.Errorf("%s = %q, want %q", c.src, got, c.want)
		}
	}
}

func TestRegExpLiteralIsolation(t *testing.T) {
	re := New().Realm()
	got := mustRun(t, re, `
		function lit() {return /a+/g}
		const seen = new WeakSet(), values = new WeakMap();
		for (let i = 0; i < 300; i++) {
			const a = lit(), b = lit();
			if (a === b || seen.has(a) || seen.has(b)) throw Error("identity");
			seen.add(a);
			values.set(b, i);
			if (seen.has(b) || values.has(a) || values.get(b) !== i) throw Error("weak key");
			if (!a.test("aa") || b.lastIndex !== 0 || a.lastIndex !== 2) throw Error("lastIndex");
			a.compile("b", "i");
			if (!a.test("B") || !b.test("aa") || !seen.has(a)) throw Error("compile");
			const c = lit();
			c.compile("c", "g");
			if (!c.test("c") || lit().source !== "a+" || lit().lastIndex !== 0) throw Error("literal");
		}
		"ok"
	`)
	if got.String() != "ok" {
		t.Fatal(got)
	}
}

func TestRegExpLiteralSnapshot(t *testing.T) {
	r := New()
	pattern, flags := NewString("abc"), NewString("g")
	a := r.newRegExpFromLiteral(pattern, flags)
	b := r.newRegExpFromLiteral(pattern, flags)
	snapshot := a.Snapshot()
	if a == b || a.ext != b.ext || snapshot.ext == a.ext || snapshot.sharedExt {
		t.Fatal("invalid extension sharing")
	}
	// Exercise the first write without touching the per-object property slots.
	before := b.internal()
	a.extend().internal = nil
	if b.internal() != before || snapshot.internal() != before || b.internal() == nil {
		t.Fatal("mutating one literal changed another")
	}
}

// An indexed match can stay private, but exposing the result, even to an
// inherited getter or a closure, must always yield ordinary distinct arrays.
func TestLocalRegExpResults(t *testing.T) {
	cases := []struct{ src, want string }{
		{`function f(re,s) {
            let m,out="";
            for (let i=0;i<40;i++){
                re.lastIndex=i;
                if (m=re.exec(s)) out+=m[0]+(m[1]||"-");
            }
            return out+":"+re.lastIndex+":"+RegExp.lastMatch
        }
        f(/(b)?a/gy,"abaa")`, "a-baba-a-:0:a"},
		{`function f(re) {
            let m,a=[];
            for(let i=0;i<2;i++)if(m=re.exec("ab"))a.push(m);
            return [a[0]===a[1],a[0][0],a[1].index,a[0].input,a[0].length].join()
        }
        f(/./g)`, "false,a,1,ab,1"},
		{`function f(re) {
            let m,a;
            for(let i=0;i<2;i++){m=re.exec("ab");if(!i)a=m}
            return [a===m,a[0],m[0]].join()
        }
        f(/./g)`, "false,a,b"},
		{`function f(re){
            let old, out="";
            for (let i=0;i<2;i++){
                let m=re.exec("ab");
                if (i===0) old=()=>m;
                out+=m[0]
            }
            return out+old()[0]
        }
        f(/./g)`, "aba"},
		{`function f(re) {let m;let old;
            for(let i=0;i<2;i++){m=re.exec("ab");if(!i)old=eval("m")}
            return old[0]+m[0]
        }
        f(/./g)`, "ab"},
		{`function f(re) {let m;
            try {m=re.exec("a");throw 1} catch(e){return m.input+":"+m.index}
        }
        f(/a/)`, "a:0"},
		{`function f(re) {let m; if(m=re.exec("abc"))return m[0]; return "none"}
        [f(/a/),f({exec:()=>["custom"]}),f({exec:()=>0}),f(/b/)].join()`, "a,custom,none,b"},
		{`let old,seen=0;
        function f(re) {let s="";for(let i=0;i<2;i++){let m=re.exec("ab");s+=m[1]}return s}
        Object.defineProperty(Array.prototype,1,{get(){seen++; if(!old)old=this;return this[0]},configurable:true});
        let s=f(/./g);delete Array.prototype[1];[seen,s,old[0],old.index,old.input].join()`, "2,ab,a,0,ab"},
		{`function* g(re,s) {let m; while(m=re.exec(s)){yield m[0];yield m[1]}}
        const a=g(/(.)/g,"ab"),b=g(/(.)/g,"xy");
        [a.next(),b.next(),a.next(),b.next(),a.next(),b.next()].map(x=>x.value).join("")`, "axaxby"},
		{`function f(re,n){let m; if(m=re.exec(""+n))return (n?f(re,n-1):"")+m[0]} f(/./,5)`, "012345"},
		{`function f(re,s){
            let m, out="";
            for(let i=0;i<s.length;i++){
                if(i%2){m=re.exec(s[i]);out+=m[1]}
                else {m=/./.exec(s[i]);out+=m[0]}
            }
            return out
        }
        f(/(.)/d,"abcd")`, "abcd"},
		{`function f(re){let m; if(m=re.exec("a"))return m[0]();}
        f({exec(){return {x:17,0(){return this.x}}}})`, "17"},
		{`function f(re){return re.exec("x")||42}
        let m=f(/x/);[Array.isArray(m),m.length,m.index,f(/a/)].join()`, "true,1,0,42"},
		{`function f(re){if(re.exec("ab"))return re.lastIndex;return -1}
        let re=/a/g; [f(re), f(re),re.lastIndex].join()`, "1,-1,0"},
	}
	for _, tc := range cases {
		if got := runJS(t, tc.src); got != tc.want {
			t.Errorf("%s = %q, want %q", tc.src, got, tc.want)
		}
	}
}

func TestLiteralMatchCalls(t *testing.T) {
	got := runJS(t, `
	 function scan(s, re) { return s.match(re) }
	 function pass(re) { return re }
	 function caller(s) { return scan(s, /^(a)/y) }
	 function direct(s) { return s.match(/(a)/g) }
	 for (let i=0; i<500; i++) {
	   const a = caller("ab"), b = caller("aa");
	   if (a===b || a[1]!=="a" || a.input!=="ab" || b.index!==0 || caller("ba")!==null)
	     throw Error("shared match result or lastIndex");
	   if (direct("aa").length!==2 || RegExp.$1!=="a") throw Error("global match");
	 }
	 let getter=0;
	 const receiver={match(re){return re}};
	 const a=caller(receiver), b=caller(receiver);
	 const old=String.prototype.match;
	 Object.defineProperty(String.prototype,"match",{get(){getter++;return pass},configurable:true});
	 let c=caller("abc"), d=caller("abc"), e=direct("ab");
	 Object.defineProperty(String.prototype,"match",{value:old,configurable:true,writable:true});
	 RegExp.prototype[Symbol.match]=function(){return this};
	 let f=caller("a"),g=caller("a");
	 [a!==b,a.sticky,b.lastIndex,c!==d,d.sticky,e.global,getter,f!==g,f.sticky].join()
	`)
	if got != "true,true,0,true,true,true,3,true,true" {
		t.Fatal(got)
	}
}

func TestLiteralMatchCallRealm(t *testing.T) {
	r := New()
	main, other := r.Realm(), r.NewRealm()
	fn := mustRun(t, other, `function scan(s,re) { return s.match(re) }; scan("a",/a/); scan`)
	main.Global().Set("scan", fn)
	mustRun(t, other, `String.prototype.match = re => re`)
	v := mustRun(t, main, `function call(){return scan("a",/a/)};call() instanceof RegExp && call()!==call()`)
	if v != Bool(true) {
		t.Fatal(v)
	}
}

func TestLiteralRegExpMethods(t *testing.T) {
	got := runJS(t, `
	 function test(s){return /a/gy.test(s)}
	 function exec(s){return /(a)/gy.exec(s)}
	 function match(s){const m = /(a)/gy.exec(s); return m && m[1]}
	 for(let i=0;i<700;i++){
	   if(!test("ab") || test("ba") || match("ab")!=="a" || match("ba")!==null)
	     throw Error("wrong lastIndex or capture");
	   let a=exec("ab"), b=exec("aa");
	   if(a===b || a.input!=="ab" || a.index!==0 || b[0]!=="a")throw Error("result identity");
	 }
	 let count=0;
	 const o={toString(){ count++; return "a" }};
	 const ok=test(o)&&exec(o)[1]==="a";
	 let before=false;
	 try { /a/.test(x); let x="a"; } catch(e){before=e instanceof ReferenceError}
	 let seen=[];
	 Object.defineProperty(RegExp.prototype,"exec",{get(){
	   seen.push(this);
	   return function(){return this}
	 }});
	 let a=exec("a"),b=exec("a");
	 [ok,count,before,a!==b,a===seen[0],b===seen[1],test("z"),seen.length].join()
	`)
	if got != "true,2,true,true,true,true,true,3" {
		t.Fatal(got)
	}
}
