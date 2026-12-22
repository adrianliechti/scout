package browser

import (
	"errors"
	"fmt"
	"regexp"
	"unicode/utf16"

	"github.com/adrianliechti/scout/js"
)

func toUTF16(s string) []uint16 { return utf16.Encode([]rune(s)) }

func fromUTF16(u []uint16) string { return string(utf16.Decode(u)) }

func utf16Len(s string) int {
	n := 0
	for _, r := range s {
		if r >= 0x10000 {
			n += 2
		} else {
			n++
		}
	}
	return n
}

func toError(r any) error {
	switch v := r.(type) {
	case error:
		return v
	case *js.Object:
		if m := jsGet(v, "message"); !m.IsUndefined() {
			return errors.New(toStr(m))
		}
		return errors.New(toStr(v.Value()))
	case js.Value:
		return errors.New(toStr(v))
	}
	return fmt.Errorf("%v", r)
}

func (c *Context) resolvedPromise(v js.Value) js.Value {
	p, resolve, _ := c.realm().NewPromise()
	resolve(v)
	return p.Value()
}

func (c *Context) rejectedPromise(v js.Value) js.Value {
	p, _, reject := c.realm().NewPromise()
	reject(v)
	return p.Value()
}

func mustRe(s string) *regexp.Regexp { return regexp.MustCompile(s) }
