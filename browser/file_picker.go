package browser

import (
	"context"

	"golang.org/x/net/html"

	"github.com/adrianliechti/scout/js"
)

// FilePickerOptions describes a file input and the origin requesting files.
// Accept is the input's accept attribute. Directory is webkitdirectory.
type FilePickerOptions struct {
	Origin, Accept      string
	Multiple, Directory bool
}

// FilePicker prompts the user for files. The browser calls it on a separate
// goroutine and cancels ctx when the document goes away. Returning no files
// or an error cancels the selection and preserves the input's previous files.
// Supply only user-selected content and never expose absolute paths.
type FilePicker func(ctx context.Context, opts FilePickerOptions) ([]InputFile, error)

// pickFiles runs after an uncanceled click (including a label's forwarded
// click), or for input.showPicker(). Script can open it only on a user gesture.
func (c *Context) pickFiles(n *html.Node, explicit bool) {
	if c.isDisabled(n) {
		if explicit {
			c.throwDOM("InvalidStateError", "The input is disabled.")
		}
		return
	}
	if _, active := c.activationState(); !active {
		if explicit {
			c.throwDOM("NotAllowedError", "A file picker requires user activation.")
		}
		return
	}
	p := c.page
	pick := p.b.opts.FilePicker
	if pick == nil || c.cancelFilePicker != nil || c.disposed {
		return
	}
	// Consume this gesture in the document and the ancestors notified by it.
	for f := c.bctx(); f != nil; f = f.parent {
		if f.ctx != nil && f.ctx != c && f.ctx.activation == c.activation {
			f.ctx.activation = f.ctx.activation.Add(-transientActivationDuration)
		}
	}
	c.activation = c.activation.Add(-transientActivationDuration)
	opts := FilePickerOptions{
		Origin: c.origin(), Accept: attr(n, "accept"),
		Multiple: hasAttr(n, "multiple"), Directory: hasAttr(n, "webkitdirectory"),
	}
	ctx, cancel := context.WithCancel(context.Background())
	c.cancelFilePicker = cancel
	go func() {
		defer cancel()
		files, err := pick(ctx, opts)
		if ctx.Err() != nil {
			return
		}
		p.post(func() {
			c.cancelFilePicker = nil
			if c.disposed || inputType(n) != "file" || c.isDisabled(n) {
				return
			}
			if err != nil || len(files) == 0 {
				c.dispatchSimple(c.wrap(n), "cancel", true, false)
				return
			}
			if !opts.Multiple && !opts.Directory {
				files = files[:1]
			}
			if err := c.SetInputFiles(n, files, false); err != nil {
				p.log.Warn("cannot select files", "error", err)
			}
		})
	}()
}

// Keep the display name and count with the FileList so painting a file
// input never needs to call a script getter.
type fileSelection struct {
	list  js.Value
	first string
	count int
}

func (c *Context) setFileList(n *html.Node, list js.Value) {
	s := fileSelection{list: list}
	if o, ok := asObj(list); ok {
		for {
			f, ok := o.OwnData(itoa(s.count))
			if !ok {
				break
			}
			if s.count == 0 {
				if name, ok := assertFunction(jsGet(c.native, "fileName")); ok {
					if v, err := name(js.Undefined, f); err == nil {
						s.first = v.String()
					}
				}
			}
			s.count++
		}
	}
	c.hstate().files[n] = s
	c.lyStateChanged(n)
}
