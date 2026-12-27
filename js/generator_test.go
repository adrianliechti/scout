package js

import "testing"

func TestAsyncFrameReuse(t *testing.T) {
	r := New()
	_, err := r.RunScript("async.js", `
		let done = "pending", resume = [], cleanup = [], closures = [];
		async function task(n) {
			let local = {n};
			try {
				await new Promise(resolve => {resume[n] = resolve});
				if (n % 3 === 0) throw n;
			} catch (e) {
				if (e !== n) throw Error("wrong exception " + e);
			} finally {
				cleanup.push(n);
			}
			return () => local.n + n;
		}
		async function* gen(n) {
			try { yield await n; return n+1; }
			finally { cleanup.push(-n); }
		}
		async function exercise() {
			const active = Array.from({length:80}, (_,i) => task(i));
			for (let i = active.length-1; i >= 0; --i) {
				resume[i]();
				closures[i] = await active[i];
				if (cleanup.pop() !== i) throw Error("wrong task");
			}
			let saved = [];
			for (let i = 0; i < 200; i++) {
				let g = gen(i);
				if ((await g.next()).value !== i) throw Error("first");
				const [a,b,c] = await Promise.all([g.next(),g.next(),g.return(i)]);
				if (!a.done || a.value !== i+1 || !b.done || b.value !== undefined ||
					!c.done || c.value !== i || cleanup.pop() !== -i) throw Error("completion");
				saved.push(g);
				const unopened = gen(i);
				if ((await unopened.return(Promise.resolve(i))).value !== i) throw Error("return");
				try { await gen(i).throw(i); throw Error("missing rejection"); }
				catch (e) { if (e !== i) throw e; }
				if (!(await unopened.next()).done || cleanup.length) throw Error("closed");
			}
			for (let g of saved) if (!(await g.next()).done) throw Error("reopened");
			for (let i = 0; i < closures.length; ++i) {
				if (closures[i]() !== 2*i) throw Error("capture " + i);
			}
			return "ok";
		}
		exercise().then(v => done = v, e => done = String(e));
	`)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := r.RunScript("done.js", "done"); err != nil || got.String() != "ok" {
		t.Fatalf("result %v, error %v", got, err)
	}
	if len(r.asyncFrames) == 0 || len(r.asyncFrames) > 32 {
		t.Fatalf("retained %d frames", len(r.asyncFrames))
	}
	for _, fr := range r.asyncFrames {
		if fr.fnObj != nil || fr.clo != nil || fr.code != nil || fr.gen != nil || fr.module != nil || fr.pendingExc != nil {
			t.Fatal("completed async frame retained its owner")
		}
		for _, v := range fr.buf[:cap(fr.buf)] {
			if v != Undefined {
				t.Fatal("completed async frame retained a value")
			}
		}
		for _, c := range fr.cells[:cap(fr.cells)] {
			if c != nil {
				t.Fatal("completed async frame retained a captured cell")
			}
		}
	}
}

func TestAsyncGeneratorReturnOrder(t *testing.T) {
	r := New()
	_, err := r.RunScript("return.js", `
		let events = [];
		async function* bare() { return; }
		async function* explicit() { return undefined; }
		Promise.resolve().then(() => events.push("one")).then(() => events.push("two"));
		bare().next().then(() => events.push("bare"));
		explicit().next().then(() => events.push("explicit"));
	`)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := r.RunScript("order.js", "events.join()"); err != nil || got.String() != "one,bare,two,explicit" {
		t.Fatalf("return order: %v (%v)", got, err)
	}
	_, err = r.RunScript("delegate.js", `
		events.length = 0;
		const inner = {
			[Symbol.asyncIterator]() {return this;},
			next() {return {value:1,done:false};},
			get return() {
				events.push("return");
				return x => ({done:true, value:x});
			},
			throw(e) {events.push("throw " + e); return {done:true};}
		};
		async function* wrap() {yield* inner}
		(async function() {
			let a=wrap();
			await a.next();
			let v=await a.return({get then(){events.push("then");return resolve=>resolve(17)}});
			events.push(v.value);
			let b=wrap();
			await b.next();
			await b.return(Promise.reject(42));
		})();
	`)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := r.RunScript("delegated.js", "events.join()"); err != nil || got.String() != "then,return,17,throw 42" {
		t.Fatalf("delegation order: %v (%v)", got, err)
	}
}

func TestAsyncFromSyncClose(t *testing.T) {
	rt := New()
	_, err := rt.RunScript("close.js", `
		let log = [];
		async function check(poisonValue) {
			const it = {
				[Symbol.iterator]() { return this; },
				next() {
					return {done:false, get value() {
						if (poisonValue) throw "value";
						const p = Promise.resolve(1);
						Object.defineProperty(p,"constructor",{get(){throw "constructor"}});
						return p;
					}};
				},
				return() {log.push("closed");throw "ignored";}
			};
			try {for await (let _ of it) {break}} catch(e) {log.push(e);}
		}
		check(true).then(()=>check(false));
	`)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := rt.RunScript("log.js", "log.join()"); err != nil || got.String() != "value,closed,constructor" {
		t.Fatalf("iterator close: %v (%v)", got, err)
	}
}
