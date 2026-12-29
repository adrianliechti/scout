package browser

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/internal/office"
	"github.com/adrianliechti/scout/internal/pdf"
	"github.com/adrianliechti/scout/layout"
	"github.com/adrianliechti/scout/layout/font"
	"github.com/adrianliechti/scout/paint"
)

// Index during the fetch, off the page loop for network navigations.
// Ordinary resource requests (including fetch) still get the original PDF.
// An office document (office.go) is viewed the same way.
type pdfView struct {
	doc            *pdf.Document
	office         *office.Document
	file           *pdfFile
	title, message string
	first          int
	sheets         []*html.Node // nil once a sheet has its drawing and text
	remaining      int
	tree           *layout.Tree
	view           layout.Rect
}

func pdfType(mimeType string) bool {
	return mimeType == "application/pdf" || mimeType == "application/x-pdf" || mimeType == "text/pdf"
}

// SetPDF replaces the document with a PDF and waits for load. As with
// navigation to a PDF, a file that cannot be opened shows an error page.
func (p *Page) SetPDF(ctx context.Context, data []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(data) > pdfMemoryLimit {
		var res resourceResponse
		if err := res.bufferPDF(ctx, bytes.NewReader(data), int64(len(data))); err != nil {
			return err
		}
		return p.setPDF(ctx, &res)
	}
	return p.setPDF(ctx, &resourceResponse{body: bytes.Clone(data)})
}

// SetPDFReader is like SetPDF for an input stream. It reads the stream
// before returning and does not close it.
func (p *Page) SetPDFReader(ctx context.Context, r io.Reader) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	var res resourceResponse
	if err := res.bufferPDF(ctx, r, -1); err != nil {
		return err
	}
	return p.setPDF(ctx, &res)
}

func (p *Page) setPDF(ctx context.Context, res *resourceResponse) error {
	return p.setView(ctx, readPDF(ctx, res), "application/pdf")
}

func (p *Page) setView(ctx context.Context, view *pdfView, contentType string) error {
	if err := ctx.Err(); err != nil {
		view.file.close()
		return err
	}
	return p.setContent(ctx, &fetchedDocument{pdf: view, contentType: contentType})
}

// Only PDF plug-ins become child browsing contexts. Other object and
// embed elements keep the existing image path. The viewer's own drawing
// elements have no source, so they can never load another viewer.
func pdfSource(n *html.Node) string {
	var src string
	switch n.Data {
	case "object":
		src = strings.TrimSpace(attr(n, "data"))
	case "embed":
		src = strings.TrimSpace(attr(n, "src"))
	default:
		return ""
	}
	if src == "" {
		return ""
	}
	if typ := attr(n, "type"); typ != "" {
		if pdfType(mimeOf(typ)) {
			return src
		}
		return ""
	}
	if strings.HasPrefix(src, "data:") {
		header, _, _ := strings.Cut(src[5:], ",")
		typ, _, _ := strings.Cut(header, ";")
		if pdfType(strings.ToLower(typ)) {
			return src
		}
		return ""
	}
	p, _, _ := strings.Cut(src, "#")
	p, _, _ = strings.Cut(p, "?")
	if strings.EqualFold(fileExt(p), ".pdf") {
		return src
	}
	return ""
}

// fragmentPage returns the index of the page that a fragment asks for.
func fragmentPage(fragment string, pages int) int {
	fragment, _, _ = strings.Cut(fragment, "&")
	if s, ok := strings.CutPrefix(fragment, "page="); ok {
		if n, _ := strconv.Atoi(s); n > 0 && n <= pages {
			return n - 1
		}
	}
	return 0
}

func readPDF(ctx context.Context, res *resourceResponse) *pdfView {
	v := &pdfView{title: res.documentName()}
	if v.title == "" {
		v.title = "PDF document"
	}
	var doc *pdf.Document
	var err error
	if f := res.pdfFile; f != nil {
		doc, err = pdf.IndexReader(ctx, f, f.size)
	} else {
		doc, err = pdf.Index(ctx, res.body)
	}
	if err == nil {
		if res.url != nil {
			v.first = fragmentPage(res.url.Fragment, len(doc.Pages))
		}
		err = doc.LoadPage(ctx, v.first)
	}
	switch {
	case errors.Is(err, pdf.ErrEncrypted):
		v.message = "This PDF is encrypted. Open an unprotected copy to view it."
	case errors.Is(err, pdf.ErrLimit):
		v.message = "This PDF is too large or complex to display."
	case err != nil:
		v.message = "Couldn’t open this PDF. The file may be damaged or incomplete."
	default:
		v.doc, v.file = doc, res.pdfFile
		if doc.Title != "" {
			v.title = doc.Title
		}
	}
	if err != nil {
		res.pdfFile.close()
	}
	return v
}

// Construct nodes directly. PDF data only becomes text, metadata or a
// checked link destination, never HTML, stylesheet source or script.
// Styles here belong to the viewer even when the response restricts CSS.
func (c *Context) pdfElement(parent *html.Node, tag, style string) *html.Node {
	n := newElement(tag, "")
	if style != "" {
		setAttrRaw(n, "style", style)
		c.allowStyle(n, style)
	}
	parent.AppendChild(n)
	return n
}

func (c *Context) showPDF(v *pdfView) {
	if v.file != nil {
		c.onDispose = append(c.onDispose, v.file.close)
	}
	if v.office != nil {
		c.showOffice(v)
		return
	}
	c.parsePending, c.source = false, nil
	c.doc.AppendChild(&html.Node{Type: html.DoctypeNode, Data: "html"})
	root := c.pdfElement(c.doc, "html", "")
	head := c.pdfElement(root, "head", "")
	c.pdfElement(head, "title", "").AppendChild(newText(v.title))
	body := c.pdfElement(root, "body", "margin:0;background:#525659;font-family:Arial,sans-serif")
	if v.doc == nil {
		msg := c.pdfElement(body, "main", "margin:15vh auto;padding:24px;max-width:440px;line-height:1.5;color:#222;background:white")
		msg.AppendChild(newText(v.message))
		return
	}
	for _, m := range [][2]string{{"author", v.doc.Author}, {"description", v.doc.Subject}} {
		if m[1] != "" {
			n := c.pdfElement(head, "meta", "")
			setAttrRaw(n, "name", m[0])
			setAttrRaw(n, "content", m[1])
		}
	}
	main := c.pdfElement(body, "main", "padding:16px 0 1px")
	v.sheets = make([]*html.Node, len(v.doc.Pages))
	for i := range v.doc.Pages {
		v.sheets[i] = c.pdfSheet(main, &v.doc.Pages[i], i+1, len(v.doc.Pages))
	}
	// Leave scrolling, focus and history to normal fragment navigation.
	// Even one long sheet (e.g. a Scout export) can have many targets.
	placed := make(map[string]bool)
	for i := range v.doc.Pages {
		for _, link := range v.doc.Pages[i].Links {
			if link.Page == 0 || link.Top == 0 {
				continue
			}
			href, _ := pdfDestination(link)
			if !placed[href] {
				placed[href] = true
				page := link.Page - 1
				style := fmt.Sprintf("position:absolute;left:0;top:%.5f%%;width:1px;height:1px;pointer-events:none", 100*link.Top/v.doc.Pages[page].Height)
				setAttrRaw(c.pdfElement(v.sheets[page], "span", style), "id", href[1:])
			}
		}
	}
	c.pdfContents(v.sheets[v.first], &v.doc.Pages[v.first])
	v.sheets[v.first] = nil
	v.remaining = len(v.sheets) - 1
	if v.remaining > 0 {
		c.lyState().pdf = v
		if c.wantsRealm() {
			c.completePDF() // new-document scripts can inspect the DOM before load
		}
	}
}

// Each sheet is one drawing with selectable lines and interactive link
// rectangles above it. Use the same proportions for all three so they
// stay aligned as the viewport changes. A PDF point is 1/72 inch.
func (c *Context) pdfSheet(main *html.Node, p *pdf.Page, number, total int) *html.Node {
	sheet := c.pdfElement(main, "section", fmt.Sprintf(
		"position:relative;overflow:hidden;margin:0 auto 16px;background:white;box-shadow:0 2px 6px #0006;width:%.4fpx;max-width:96vw;aspect-ratio:%.5f/%.5f", p.Width*96/72, p.Width, p.Height))
	setAttrRaw(sheet, "id", "page="+strconv.Itoa(number))
	setAttrRaw(sheet, "data-page", strconv.Itoa(number))
	setAttrRaw(sheet, "aria-label", fmt.Sprintf("Page %d of %d", number, total))
	return sheet
}

// A page's size and fragment targets don't depend on its contents. Keep
// the original section when adding the drawing and selection layer, so
// loading a page cannot change the scroll range or a link's destination.
func (c *Context) loadPDFSheet(v *pdfView, i int) {
	sheet := v.sheets[i]
	v.sheets[i] = nil
	v.remaining--
	if v.remaining == 0 {
		c.ly.pdf = nil
	}
	if v.office != nil {
		c.loadOfficePage(v, sheet, i)
		return
	}
	prev := sheet.LastChild
	if err := v.doc.LoadPage(c.resourceContext(), i); err != nil {
		c.pdfElement(sheet, "p", "position:relative;text-align:center").AppendChild(newText("Couldn’t display this PDF page."))
	} else {
		c.pdfContents(sheet, &v.doc.Pages[i])
	}
	var added []*html.Node
	for n := sheet.LastChild; n != prev; n = n.PrevSibling {
		added = append(added, n)
	}
	slices.Reverse(added)
	c.queueMutation(mutationRecord{typ: "childList", target: sheet, prev: prev, added: added})
}

// Use the laid-out sheets so mixed page sizes, zoom, frames and direct
// jumps all hit the right page. The next layout includes the new nodes.
func (c *Context) pdfInView(tree *layout.Tree, view layout.Rect) bool {
	v := c.ly.pdf
	if tree == nil || v == nil || v.tree == tree && v.view == view {
		return false
	}
	v.tree, v.view = tree, view
	changed := false
	for i, sheet := range v.sheets {
		if sheet != nil {
			if b := tree.Box(sheet); b != nil && !b.BorderBox().Intersect(view).Empty() {
				c.loadPDFSheet(v, i)
				changed = true
			}
		}
	}
	if changed {
		v.tree = nil // the mutation will replace the tree on the next layout
	}
	return changed
}

// DOM readers, including text extraction and find, need all the pages
// even when no viewport has visited them.
func (c *Context) completePDF() {
	if c.ly != nil && c.ly.office != nil && c.ly.office.passes == 0 {
		c.layoutTree() // makes the pages
	}
	if c.ly == nil || c.ly.pdf == nil {
		return
	}
	v := c.ly.pdf
	for i, sheet := range v.sheets {
		if sheet != nil {
			c.loadPDFSheet(v, i)
		}
	}
}

func (c *Context) pdfContents(sheet *html.Node, p *pdf.Page) {
	page := c.pdfElement(sheet, "embed", "display:block;position:absolute;left:0;top:0;width:100%;height:100%;pointer-events:none")
	setAttrRaw(page, "type", "application/pdf")
	setAttrRaw(page, "aria-hidden", "true")
	c.lyState().pdfPages.set(page, paint.PDFPage(p))

	ink := "transparent"
	if p.Unreadable && len(p.Items) == 0 {
		ink = "black"
		if len(p.Text) == 0 {
			c.pdfElement(sheet, "p", "position:relative;text-align:center").AppendChild(newText("Couldn’t display this PDF page."))
		}
	}
	// PDF link annotations supply only a rectangle. When one covers a
	// line of text, put the line inside the link in reading order so
	// copy, Markdown and accessibility get the original label.
	links := make([]pdfLink, 0, len(p.Links))
	for _, link := range p.Links {
		if href, label := pdfDestination(link); href != "" {
			links = append(links, pdfLink{rect: link.Rect, href: href, label: label})
		}
	}
	face, _ := font.Face(font.Sans, 400, false)
	paper := layout.Rect{W: p.Width, H: p.Height}
	for _, l := range p.Text {
		parent, box := sheet, paper
		if l.Angle == 0 && len(p.Text)*len(links) <= 1_000_000 {
			for i := range links {
				a := &links[i]
				r, mid := a.rect, l.Y-0.35*l.Size
				if !a.used && r.H < 2*l.Size && mid >= r.Y && mid <= r.Bottom() &&
					l.X >= r.X-0.25*l.Size && l.X+l.Width <= r.Right()+0.25*l.Size {
					parent, box = a.appendTo(c, sheet, paper), r
					break
				}
			}
		}
		// A line's anchor is its baseline. CSS positions the top left
		// of its line box. Match the line width even for subset fonts.
		sin, cos := math.Sincos(l.Angle)
		x, y := l.X+0.84*l.Size*sin, l.Y-0.84*l.Size*cos
		style := fmt.Sprintf("position:absolute;left:%.5f%%;top:%.5f%%;white-space:pre;line-height:1;color:%s;font-size:min(%.4fpx,%.5fvw)",
			100*(x-box.X)/box.W, 100*(y-box.Y)/box.H, ink, l.Size*96/72, l.Size*96/p.Width)
		scale := 1.0
		if w := face.Measure(l.Text, l.Size); w > 0 && l.Width > 0 {
			scale = l.Width / w
		}
		if l.Angle != 0 || math.Abs(scale-1) > 0.01 {
			style += fmt.Sprintf(";transform-origin:0 0;transform:rotate(%.6frad) scaleX(%.5f)", l.Angle, scale)
		}
		c.pdfElement(parent, "div", style).AppendChild(newText(l.Text))
	}
	for i := range links {
		if a := &links[i]; !a.used {
			setAttrRaw(a.appendTo(c, sheet, paper), "aria-label", a.label)
		}
	}
}

type pdfLink struct {
	rect        layout.Rect
	href, label string
	used        bool
}

func (link *pdfLink) appendTo(c *Context, sheet *html.Node, paper layout.Rect) *html.Node {
	r := link.rect
	a := c.pdfElement(sheet, "a", fmt.Sprintf("position:absolute;display:block;text-decoration:none;left:%.5f%%;top:%.5f%%;width:%.5f%%;height:%.5f%%",
		100*r.X/paper.W, 100*r.Y/paper.H, 100*r.W/paper.W, 100*r.H/paper.H))
	setAttrRaw(a, "href", link.href)
	link.used = true
	return a
}

func pdfDestination(link pdf.Link) (href, label string) {
	if link.Page > 0 {
		n := strconv.Itoa(link.Page)
		href := "#page=" + n
		if link.Top > 0 {
			href += "&top=" + strconv.FormatFloat(link.Top, 'f', 2, 64)
		}
		return href, "Page " + n
	}
	u, err := url.Parse(link.URI)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return "", ""
	}
	return u.String(), u.String()
}
