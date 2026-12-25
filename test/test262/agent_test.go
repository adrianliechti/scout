package main

import (
	"strings"
	"testing"
	"time"

	"github.com/adrianliechti/scout/js"
)

func testAgentGroup(t *testing.T) *agentGroup {
	t.Helper()
	rt := js.New()
	rt.SetCanBlock(true)
	deadline := time.Now().Add(5 * time.Second)
	rt.SetDeadline(deadline)
	var printed []string
	g := newAgentGroup(rt, install262(rt, rt.Realm(), &printed), deadline)
	t.Cleanup(func() {
		g.close()
		rt.SetDeadline(time.Time{})
	})
	return g
}

func TestAgentBroadcast(t *testing.T) {
	for _, id := range []string{"-1", "9007199254740993n"} {
		t.Run(id, func(t *testing.T) {
			g := testAgentGroup(t)
			_, err := g.main.rt.Realm().RunScript("main.js", `
				const a = $262.agent;
				const sab = new SharedArrayBuffer(4);
				const id = `+id+`;
				const script = "$262.agent.receiveBroadcast(function(sab, id) {" +
					"Atomics.add(new Int32Array(sab), 0, 1);" +
					"$262.agent.report(typeof id + ':' + id); $262.agent.leaving() })";
				a.start(script);
				a.start(script);
				if (a.getReport() !== null) throw Error("early report");
				const start = a.monotonicNow();
				a.broadcast(sab, id);
				for (let i=0; i<2; i++) {
					let value;
					while ((value=a.getReport()) === null) a.sleep(1);
					if (value !== typeof id + ':' + id) throw Error(value);
				}
				if (Atomics.load(new Int32Array(sab), 0) !== 2 ||
					a.getReport() !== null || a.monotonicNow() < start) throw Error("bad broadcast");
			`)
			if status, msg := g.failure(); status != "" {
				t.Fatal(status, msg)
			}
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestAgentTimers(t *testing.T) {
	g := testAgentGroup(t)
	re := g.main.rt.Realm()
	_, err := re.RunScript("main.js", `
		const a = $262.agent;
		const sab = new SharedArrayBuffer(4);
		const wait = Atomics.waitAsync(new Int32Array(sab), 0, 0, 2000);
		a.start("$262.agent.receiveBroadcast(sab => { " +
			"setTimeout(() => { Atomics.notify(new Int32Array(sab),0); $262.agent.leaving() }, 1) })");
		var result;
		wait.value.then(status => setTimeout(() => { result = status }, 1));
		a.broadcast(sab);
	`)
	if err != nil {
		t.Fatal(err)
	}
	var result js.Value
	err = g.main.runUntil(func() bool {
		v, err := re.Global().Get("result")
		if err != nil {
			t.Fatal(err)
		}
		result = v
		return !v.IsUndefined()
	})
	if status, msg := g.failure(); status != "" {
		t.Fatal(status, msg)
	}
	if err != nil {
		t.Fatal(err)
	}
	if got := result.String(); got != "ok" {
		t.Fatal(got)
	}
}

func TestAgentCancel(t *testing.T) {
	g := testAgentGroup(t)
	_, err := g.main.rt.Realm().RunScript("main.js", `
		const a = $262.agent;
		a.start("$262.agent.receiveBroadcast(()=>{})");
		a.start("const x=new Int32Array(new SharedArrayBuffer(4)); " +
			"$262.agent.report(1); Atomics.wait(x,0,0)");
		while (a.getReport() === null) a.sleep(1);
	`)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	g.close()
	if time.Since(start) >= 2*time.Second {
		t.Fatal("worker did not stop on cancellation")
	}
	if status, msg := g.failure(); status != "" {
		t.Fatal(status, msg)
	}
}

func TestAgentFailure(t *testing.T) {
	g := testAgentGroup(t)
	_, err := g.main.rt.Realm().RunScript("main.js", `
		$262.agent.start("throw Error('broken worker')");
		for (;;) {}
	`)
	if err == nil {
		t.Fatal("parent not interrupted")
	}
	if status, msg := g.failure(); status != "fail" || !strings.Contains(msg, "broken worker") {
		t.Fatal(status, msg)
	}
}
