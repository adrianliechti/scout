package html

import (
	"io"

	"golang.org/x/net/html"
)

type (
	Tokenizer = html.Tokenizer
	Token     = html.Token
	TokenType = html.TokenType
	Attribute = html.Attribute
)

const (
	ErrorToken          = html.ErrorToken
	TextToken           = html.TextToken
	StartTagToken       = html.StartTagToken
	EndTagToken         = html.EndTagToken
	SelfClosingTagToken = html.SelfClosingTagToken
	CommentToken        = html.CommentToken
	DoctypeToken        = html.DoctypeToken
)

// NewTokenizer returns a new HTML Tokenizer for the given Reader.
func NewTokenizer(r io.Reader) *Tokenizer { return html.NewTokenizer(r) }

// EscapeString escapes special characters like "<" to become "&lt;".
func EscapeString(s string) string { return html.EscapeString(s) }

// UnescapeString unescapes entities like "&lt;" to become "<".
func UnescapeString(s string) string { return html.UnescapeString(s) }
