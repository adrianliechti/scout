package browser

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestFilePicker(t *testing.T) {
	requests := make(chan FilePickerOptions, 4)
	results := make(chan []InputFile, 1)
	b := New(Options{FilePicker: func(ctx context.Context, opts FilePickerOptions) ([]InputFile, error) {
		requests <- opts
		select {
		case f := <-results:
			return f, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}})
	defer b.Close()
	p := b.NewPage()
	done := make(chan string, 4)
	p.AddBinding("finished")
	p.Subscribe(func(e Event) {
		if e, ok := e.(BindingCalledEvent); ok {
			done <- e.Payload
		}
	})
	const page = `<!doctype html>
	<form><label for=f id=label>Upload</label><input type=file id=f name=files required multiple accept=".txt,image/*"></form>
	<button id=choose onclick="f.showPicker()">Choose</button>
	<script>
	const f = document.getElementById('f'), events = [];
	for (const type of ['input','change','cancel']) {
		f.addEventListener(type, e => {
			events.push(e.type + ':' + e.isTrusted);
			if (type !== 'input') finished(events.splice(0).join(','));
		});
	}
	</script>`
	if err := p.SetContent(t.Context(), page); err != nil {
		t.Fatal(err)
	}
	expectEval(t, p, [][2]string{
		{`f.click(); try { f.showPicker() } catch(e) { e.name }`, "NotAllowedError"},
		{`(() => { f.disabled = true; try { f.showPicker() } catch(e) { return e.name } finally { f.disabled=false } })()`, "InvalidStateError"},
		{`f.files.length + ':' + f.validity.valueMissing`, "0:true"},
	})
	click := func(id string, directory bool, files []InputFile, events string) {
		t.Helper()
		if err := p.Do(func(c *Context) { c.Click(c.byID(id)) }); err != nil {
			t.Fatal(err)
		}
		select {
		case opts := <-requests:
			if opts.Directory != directory || !opts.Multiple || opts.Accept != ".txt,image/*" {
				t.Fatalf("wrong options: %+v", opts)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("picker did not open")
		}
		// The page loop stays responsive and one gesture opens one picker.
		if got := eval(t, p, `f.click(); navigator.userActivation.isActive`); got != "false" {
			t.Fatalf("activation: %s", got)
		}
		results <- files
		select {
		case got := <-done:
			if got != events {
				t.Fatalf("events = %q, want %q", got, events)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("picker did not complete")
		}
	}
	click("label", false, []InputFile{{Name: "a.txt", Type: "text/plain", Data: []byte("abc"), LastModified: time.UnixMilli(1234)}, {Name: "b.txt"}}, "input:true,change:true")
	expectEval(t, p, [][2]string{
		{`[f.value,f.files.length,f.files[0].type,f.files[0].size,f.files[0].lastModified,f.files[0].webkitRelativePath,f.validity.valid].join('|')`, `C:\fakepath\a.txt|2|text/plain|3|1234||true`},
		{`new FormData(f.form).getAll('files').map(f => f.name).join()`, "a.txt,b.txt"},
	})
	click("f", false, nil, "cancel:true")
	expectEval(t, p, [][2]string{
		{`f.files.length`, "2"},
		{`f.value = ''; f.files.length`, "0"},
		{`f.webkitdirectory = true; f.webkitdirectory`, "true"},
	})
	click("choose", true, []InputFile{{Name: "note.txt", RelativePath: "docs/sub/note.txt"}}, "input:true,change:true")
	if err := p.Do(func(c *Context) {
		entries, ok := c.submissionEntries(c.formOwner(c.byID("f")), nil, "UTF-8")
		body, _ := formMultipart(entries, "UTF-8")
		if !ok || !strings.Contains(string(body), `filename="docs/sub/note.txt"`) {
			t.Errorf("folder upload: %s", body)
		}
	}); err != nil {
		t.Fatal(err)
	}
	expectEval(t, p, [][2]string{
		{`f.files[0].webkitRelativePath`, "docs/sub/note.txt"},
		{`f.form.reset(); [f.files.length,f.value,f.validity.valueMissing].join('|')`, "0||true"},
	})
}

func TestFilePickerNavigation(t *testing.T) {
	opened, stopped := make(chan struct{}), make(chan struct{})
	b := New(Options{FilePicker: func(ctx context.Context, opts FilePickerOptions) ([]InputFile, error) {
		close(opened)
		<-ctx.Done()
		close(stopped)
		return []InputFile{{Name: "stale"}}, nil
	}})
	defer b.Close()
	p := b.NewPage()
	const src = `<input type=file id=f>`
	if err := p.SetContent(t.Context(), src); err != nil {
		t.Fatal(err)
	}
	if err := p.Do(func(c *Context) { c.Click(c.byID("f")) }); err != nil {
		t.Fatal(err)
	}
	select {
	case <-opened:
	case <-time.After(3 * time.Second):
		t.Fatal("picker did not open")
	}
	if err := p.SetContent(t.Context(), src); err != nil {
		t.Fatal(err)
	}
	select {
	case <-stopped:
	case <-time.After(3 * time.Second):
		t.Fatal("navigation left a picker waiting")
	}
	expectEval(t, p, [][2]string{{"document.querySelector('input').files.length", "0"}})
}
