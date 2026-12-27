package js

import "testing"

func TestDisposalOrder(t *testing.T) {
	r := New()
	_, err := r.RunScript("dispose.js", `
		let log=[];
		async function run(kind) {
			log.push("start");
			block: {
				using tail = { [Symbol.dispose]() { log.push("tail"); } };
				if (kind === 0) break block;
				await using empty = null;
				if (kind === 1) break block;
				await using body = { [Symbol.asyncDispose]() { log.push("body"); } };
				await using other = undefined;
			}
			log.push("end");
		}
		Promise.resolve().then(() => log.push("a")).then(() => log.push("b")).then(() => log.push("c"));
		run(0); run(1); run(2);
	`)
	if err != nil {
		t.Fatal(err)
	}
	const expected = "start,tail,end,start,start,body,a,tail,end,tail,end,b,c"
	if v, err := r.RunScript("log.js", "log.join()"); err != nil || v.String() != expected {
		t.Fatalf("got %v (%v), want %s", v, err, expected)
	}
}

func TestDisposalFailures(t *testing.T) {
	r := New()
	_, err := r.RunScript("fail.js", `
		let log=[];
		async function nested() {
			try {
				await using a = {[Symbol.asyncDispose]() { throw "a"; }};
				using b = {[Symbol.dispose]() { throw "b"; }};
				await using c = {[Symbol.asyncDispose]() { return Promise.reject("c"); }};
				throw "original";
			} finally {log.push("finally");}
		}
		(async ()=>{
			for (let i=0; i<100; i++) {
				try { await nested() }
				catch (e) {
					while (e instanceof SuppressedError) {log.push(e.error); e=e.suppressed}
					log.push(e);
				}
			}
			const s = new AsyncDisposableStack();
			s.use(undefined); s.use(null);
			Promise.resolve().then(()=>log.push("one")).then(()=>log.push("two")).then(()=>log.push("three"));
			await s.disposeAsync();
			log.push("disposed");
		})();
	`)
	if err != nil {
		t.Fatal(err)
	}
	if v, err := r.RunScript("log.js", `
		log.join() === "finally,a,b,c,original,".repeat(100) + "one,two,disposed,three"
	`); err != nil || v.String() != "true" {
		last, _ := r.RunScript("log.js", "log.slice(-12).join()")
		t.Fatalf("disposal failed, tail %v (%v)", last, err)
	}
}
