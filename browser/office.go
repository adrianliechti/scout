package browser

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"weak"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/internal/office"
	"github.com/adrianliechti/scout/layout"
)

// Office documents are shown as ordinary elements: text can be selected,
// found, read by tools and laid out by the engine, tables are tables, and
// shapes and charts are SVG. internal/office makes the elements; nothing in
// a file becomes markup, a style sheet or a script. Slides and sheets load
// as they come into view, by the mechanism of the PDF viewer (pdf.go). The
// pages of a text document are the rows of a multi-column container: only
// the layout knows how many there are (officePages).

const (
	openXML = "application/vnd.openxmlformats-officedocument."
	macroMS = "application/vnd.ms-"

	// officeImages is the scheme of the pictures in a document. They are
	// always there already: a request for one fails.
	officeImages = "office-image"
)

// officeExtensions are the types of files. The last three are the binary
// formats of Office 97, which get a page that says so.
var officeExtensions = map[string]string{
	".docx": openXML + "wordprocessingml.document", ".dotx": openXML + "wordprocessingml.template",
	".xlsx": openXML + "spreadsheetml.sheet", ".xltx": openXML + "spreadsheetml.template",
	".pptx": openXML + "presentationml.presentation", ".potx": openXML + "presentationml.template", ".ppsx": openXML + "presentationml.slideshow",
	".docm": macroMS + "word.document.macroenabled.12", ".dotm": macroMS + "word.template.macroenabled.12",
	".xlsm": macroMS + "excel.sheet.macroenabled.12", ".xltm": macroMS + "excel.template.macroenabled.12",
	".pptm": macroMS + "powerpoint.presentation.macroenabled.12", ".potm": macroMS + "powerpoint.template.macroenabled.12", ".ppsm": macroMS + "powerpoint.slideshow.macroenabled.12",
	".doc": "application/msword", ".xls": "application/vnd.ms-excel", ".ppt": "application/vnd.ms-powerpoint",
}

var officeTypes = func() map[string]bool {
	m := map[string]bool{}
	for _, t := range officeExtensions {
		m[t] = true
	}
	return m
}()

// DocumentExtensions returns the extensions of the files that open in the
// document viewer, without the dot: PDF and the Office formats.
func DocumentExtensions() []string {
	out := []string{"pdf"}
	for e := range officeExtensions {
		out = append(out, e[1:])
	}
	slices.Sort(out[1:])
	return out
}

// IsDocumentFile reports whether a file name has one of these extensions.
func IsDocumentFile(name string) bool {
	e := strings.ToLower(path.Ext(name))
	return e == ".pdf" || officeExtensions[e] != ""
}

func officeType(mimeType string) bool { return officeTypes[strings.ToLower(mimeType)] }

// officeResponse reports whether a navigation got an office document.
// Servers often don't know the types: then the name has to say it.
func officeResponse(res *resourceResponse, mediaType string) bool {
	if officeType(mediaType) {
		return true
	}
	switch mediaType {
	case "", "application/octet-stream", "application/zip", "application/x-zip-compressed":
		return officeExtensions[strings.ToLower(fileExt(res.documentName()))] != "" && office.Sniff(res.body)
	}
	return false
}

// SetOffice replaces the document with a Word, Excel or PowerPoint file
// (Office Open XML) and waits for load. As with SetPDF, a file that cannot
// be opened shows an error page.
func (p *Page) SetOffice(ctx context.Context, data []byte) error {
	return p.SetOfficeReader(ctx, bytes.NewReader(data))
}

// SetOfficeReader is like SetOffice for an input stream. It reads the
// stream before returning and does not close it.
func (p *Page) SetOfficeReader(ctx context.Context, r io.Reader) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	res := resourceResponse{office: true}
	if err := res.bufferPDF(ctx, r, -1); err != nil {
		return err
	}
	v := readOffice(ctx, &res)
	typ := "application/octet-stream"
	if v.office != nil {
		typ = officeExtensions[map[office.Kind]string{office.Word: ".docx", office.Excel: ".xlsx", office.PowerPoint: ".pptx"}[v.office.Kind]]
	}
	return p.setView(ctx, v, typ)
}

func readOffice(ctx context.Context, res *resourceResponse) *pdfView {
	v := &pdfView{title: res.documentName()}
	if v.title == "" {
		v.title = "Office document"
	}
	var r io.ReaderAt = bytes.NewReader(res.body)
	size := int64(len(res.body))
	if f := res.pdfFile; f != nil {
		r, size = f, f.size
	}
	doc, err := office.Open(ctx, r, size)
	switch {
	case errors.Is(err, office.ErrEncrypted):
		v.message = "This document is protected by a password. Open an unprotected copy to view it."
	case errors.Is(err, office.ErrLegacy):
		v.message = "This document has the format of Office 97. Save it as .docx, .xlsx or .pptx to view it."
	case errors.Is(err, office.ErrLimit):
		v.message = "This document is too large or complex to display."
	case err != nil:
		v.message = "Couldn’t open this document. The file may be damaged or incomplete."
	default:
		v.office, v.file = doc, res.pdfFile
		if doc.Title != "" {
			v.title = doc.Title
		}
		if res.url != nil {
			v.first = fragmentPage(res.url.Fragment, len(doc.Pages))
		}
		return v
	}
	res.pdfFile.close()
	return v
}

// officeView is an open text document.
type officeView struct {
	doc    *office.Document
	runs   []*officeRun
	total  int // pages
	tree   *layout.Tree
	width  float64 // of the viewport
	passes int
}

// officeRun is a part of a text document whose pages are alike.
type officeRun struct {
	*office.Run
	paper, flow, sheets *html.Node
	pages               int
	top, bottom, extra  float64 // of the text: headers can push it
	heads, feet         []*html.Node
}

// officeGap is the space between two pages at 100%.
const officeGap = 16

const officeSlack = 1

func (c *Context) showOffice(v *pdfView) {
	c.parsePending, c.source = false, nil
	c.doc.AppendChild(&html.Node{Type: html.DoctypeNode, Data: "html"})
	root := c.pdfElement(c.doc, "html", "")
	head := c.pdfElement(root, "head", "")
	c.pdfElement(head, "title", "").AppendChild(newText(v.title))
	for _, m := range [][2]string{{"author", v.office.Author}, {"description", v.office.Subject}} {
		if m[1] != "" {
			n := c.pdfElement(head, "meta", "")
			setAttrRaw(n, "name", m[0])
			setAttrRaw(n, "content", m[1])
		}
	}
	c.viewerStyle = c.pdfElement(head, "style", "")
	c.viewerStyle.AppendChild(newText(office.Fonts()))
	switch v.office.Kind {
	case office.Word:
		c.showText(v, root)
		return
	case office.Excel:
		c.showSheets(v, root)
	default:
		c.showSlides(v, root)
	}
	if len(v.sheets) == 0 {
		return
	}
	v.remaining = len(v.sheets)
	c.lyState().pdf = v
	c.loadPDFSheet(v, v.first)
	if v.remaining > 0 && c.wantsRealm() {
		c.completePDF() // new-document scripts can inspect the DOM before load
	}
}

func (c *Context) showSlides(v *pdfView, root *html.Node) {
	body := c.pdfElement(root, "body", "margin:0;background:#525659;font-family:Arial,sans-serif")
	main := c.pdfElement(body, "main", "padding:16px 0 1px")
	for i, p := range v.office.Pages {
		s := c.pdfElement(main, "section", fmt.Sprintf("position:relative;overflow:hidden;container-type:inline-size;margin:0 auto 16px;background:white;color:black;box-shadow:0 2px 6px #0006;width:%.4fpx;max-width:96vw;aspect-ratio:%.5f/%.5f", p.Width, p.Width, p.Height))
		setAttrRaw(s, "id", "page="+strconv.Itoa(i+1))
		setAttrRaw(s, "data-page", strconv.Itoa(i+1))
		setAttrRaw(s, "aria-label", fmt.Sprintf("Slide %d of %d", i+1, len(v.office.Pages)))
		v.sheets = append(v.sheets, s)
	}
}

func (c *Context) showSheets(v *pdfView, root *html.Node) {
	body := c.pdfElement(root, "body", "margin:0;background:white;color:black;font-family:Arial,sans-serif")
	main := c.pdfElement(body, "main", "display:block;width:max-content;min-width:100%")
	pages := v.office.Pages
	for i, p := range pages {
		s := c.pdfElement(main, "section", "min-height:60vh;padding-bottom:24px")
		setAttrRaw(s, "id", "page="+strconv.Itoa(i+1))
		setAttrRaw(s, "data-page", strconv.Itoa(i+1))
		if len(pages) > 1 {
			h := c.pdfElement(s, "h2", "position:sticky;left:0;box-sizing:border-box;width:max-content;margin:0;padding:12px 14px 8px;font-size:15px;line-height:1.2;color:#107c41")
			h.AppendChild(newText(p.Name))
		}
		v.sheets = append(v.sheets, s)
	}
	if len(pages) < 2 {
		return
	}
	nav := c.pdfElement(body, "nav", "position:sticky;bottom:0;left:0;z-index:10;box-sizing:border-box;width:100vw;overflow-x:auto;white-space:nowrap;padding:0 8px;background:#f3f3f3;border-top:1px solid #c8c8c8")
	setAttrRaw(nav, "aria-label", "Sheets")
	for i, p := range pages {
		a := c.pdfElement(nav, "a", "display:inline-block;padding:7px 14px;font-size:13px;line-height:1.2;color:#333;text-decoration:none;border-right:1px solid #d6d6d6")
		setAttrRaw(a, "href", "#page="+strconv.Itoa(i+1))
		a.AppendChild(newText(p.Name))
	}
}

func (c *Context) loadOfficePage(v *pdfView, sheet *html.Node, i int) {
	nodes, err := v.office.Load(c.resourceContext(), i)
	if err != nil {
		p := newElement("p", "")
		setAttrRaw(p, "style", "position:relative;text-align:center")
		what := "This slide"
		if v.office.Kind == office.Excel {
			what = "This sheet"
		}
		if errors.Is(err, office.ErrLimit) {
			p.AppendChild(newText(what + " is too large or complex to display."))
		} else {
			p.AppendChild(newText("Couldn’t display " + strings.ToLower(what[:1]) + what[1:] + "."))
		}
		nodes = []*html.Node{p}
	}
	if v.office.Kind == office.Excel {
		c.setStyleText(sheet, "padding-bottom:24px")
	}
	c.officeAppend(v.office, sheet, nodes)
}

// officeAppend adds elements that internal/office made.
func (c *Context) officeAppend(doc *office.Document, parent *html.Node, nodes []*html.Node) {
	if len(nodes) == 0 {
		return
	}
	prev := parent.LastChild
	for _, n := range nodes {
		c.officeAdopt(doc, n)
		parent.AppendChild(n)
	}
	c.queueMutation(mutationRecord{typ: "childList", target: parent, prev: prev, added: nodes})
}

// officeAdopt allows the styles of elements and gives their pictures the
// data from the document: the response's policy is not about the viewer.
func (c *Context) officeAdopt(doc *office.Document, n *html.Node) {
	if s := attr(n, "style"); s != "" {
		c.allowStyle(n, s)
	}
	if src := attr(n, "src"); strings.HasPrefix(src, office.ImageScheme) {
		c.officeImage(doc, n, src)
	}
	for k := n.FirstChild; k != nil; k = k.NextSibling {
		c.officeAdopt(doc, k)
	}
}

func (c *Context) officeImage(doc *office.Document, n *html.Node, src string) {
	u, err := url.Parse(src)
	if err != nil {
		return
	}
	k := preloadKey(u, n)
	if c.imgPreloads[k] != nil || c.imgLoads[k].Value() != nil {
		return
	}
	data, typ := doc.Image(c.resourceContext(), src)
	l := &imageLoad{policies: len(c.cspList()), done: make(chan struct{}), settled: true,
		res: &resourceResponse{url: u, status: 200, headers: http.Header{"Content-Type": {typ}}, body: data}}
	close(l.done)
	l.w, l.h, l.ok = imageSize(data, typ)
	if c.imgPreloads == nil {
		c.imgPreloads = map[string]*imageLoad{}
	}
	if c.imgLoads == nil {
		c.imgLoads = map[string]weak.Pointer[imageLoad]{}
	}
	c.imgPreloads[k], c.imgLoads[k] = l, weak.Make(l)
}

func (c *Context) showText(v *pdfView, root *html.Node) {
	body := c.pdfElement(root, "body", "margin:0;background:#525659;font-family:Arial,sans-serif")
	main := c.pdfElement(body, "main", "padding:16px 0 1px")
	o := &officeView{doc: v.office}
	for _, r := range v.office.Runs {
		x := &officeRun{Run: r, top: r.Top, bottom: r.Bottom}
		x.paper = c.pdfElement(main, "div", "")
		x.flow = c.pdfElement(x.paper, "div", "")
		x.sheets = c.pdfElement(x.paper, "div", "")
		for _, n := range r.Flow {
			c.officeAdopt(o.doc, n)
			x.flow.AppendChild(n)
		}
		r.Flow = nil
		c.officeStyle(x)
		o.runs = append(o.runs, x)
	}
	c.lyState().office = o
}

// officeStyle sets what the size and the margins of the pages decide.
func (c *Context) officeStyle(x *officeRun) {
	put := func(n *html.Node, s string) {
		if attr(n, "style") != s {
			c.setStyleText(n, s)
		}
	}
	put(x.paper, fmt.Sprintf("position:relative;container-type:inline-size;margin:0 auto;color:black;width:%.4fpx;max-width:96vw;aspect-ratio:%.5f/%.5f",
		x.Width, x.Width, float64(max(1, x.pages))*(x.Height+officeGap)))
	s := "padding:" + x.U(x.top) + " " + x.U(x.Right) + " 0 " + x.U(x.Left) + ";columns:" + strconv.Itoa(x.Columns) + ";column-gap:" + x.U(x.Gap) +
		// (a line that just fits must not go over by rounding)
		";column-height:" + x.U(x.textHeight()+officeSlack) + ";column-wrap:wrap;row-gap:" + x.U(x.Height+officeGap-x.textHeight()-officeSlack) + ";column-fill:auto;orphans:2;widows:2"
	if x.Rule {
		s += ";column-rule:1px solid"
	}
	put(x.flow, s)
}

func (x *officeRun) textHeight() float64 { return max(20, x.Height-x.top-x.bottom) }

// officePages makes the pages that the text of a layout needs, with their
// headers and footers. It reports whether the document changed, so that it
// has to be laid out again: a page count can be in the headers, and tall
// headers take space from the text.
func (c *Context) officePages(tree *layout.Tree) bool {
	v := c.ly.office
	if tree == nil || v.tree == tree {
		return false
	}
	if w, _ := c.viewport(); w != v.width {
		v.width, v.passes = w, 0
	}
	if v.tree = tree; v.passes >= 10 {
		return false
	}
	v.passes++
	version := c.mutationVersion
	total, changed := 0, false
	for _, x := range v.runs {
		paper, flow := tree.Box(x.paper), tree.Box(x.flow)
		if paper == nil || flow == nil || paper.BorderBox().W <= 0 {
			return false
		}
		k := x.Width / paper.BorderBox().W
		h := flow.BorderBox().H*k - x.top
		n := int(math.Round((h-x.textHeight()-officeSlack)/(x.Height+officeGap))) + 1
		n = max(1, min(n, 5000))
		changed = changed || n != x.pages
		x.pages = n
		total += n
	}
	if changed || total != v.total {
		v.total = total
		n, number := 0, 1
		for _, x := range v.runs {
			if x.First > 0 {
				number = x.First
			}
			c.officeSheets(v, x, n, number)
			n += x.pages
			number += x.pages
		}
		return true
	}
	for _, x := range v.runs {
		k := x.Width / tree.Box(x.paper).BorderBox().W
		tall := func(l []*html.Node, i int) float64 {
			if i < len(l) && l[i] != nil {
				if b := tree.Box(l[i]); b != nil {
					return b.BorderBox().H * k
				}
			}
			return 0
		}
		if x.Fixed || x.pages == 0 {
			continue
		}
		// The first page can have a header of its own. Text starts lower
		// on it when that is taller.
		i := min(1, x.pages-1)
		need := func(h, at, margin float64) float64 {
			if h == 0 {
				return margin
			}
			return min(max(margin, at+h), x.Height/2)
		}
		top := need(tall(x.heads, i), x.HeaderAt, x.Top)
		bottom := need(max(tall(x.feet, 0), tall(x.feet, i)), x.FooterAt, x.Bottom)
		extra := max(0, need(tall(x.heads, 0), x.HeaderAt, x.Top)-top)
		if math.Abs(top-x.top) > 0.5 || math.Abs(bottom-x.bottom) > 0.5 {
			x.top, x.bottom = top, bottom
			c.officeStyle(x)
		}
		if math.Abs(extra-x.extra) > 0.5 && x.flow.FirstChild != nil {
			x.extra = extra
			n := newElement("div", "")
			s := "height:" + x.U(extra)
			setAttrRaw(n, "style", s)
			c.allowStyle(n, s)
			next := x.flow.FirstChild
			x.flow.InsertBefore(n, next)
			c.queueMutation(mutationRecord{typ: "childList", target: x.flow, next: next, added: []*html.Node{n}})
		}
	}
	if c.mutationVersion != version {
		return true
	}
	// Drawings at a place of their page go to the one their text is on.
	for _, x := range v.runs {
		at := tree.Box(x.paper).BorderBox()
		for _, a := range x.Anchored {
			if a.Node.Parent == nil {
				continue
			}
			page := 0
			if r := tree.Rects(a.Node.Parent); len(r) > 0 {
				page = max(0, min(x.pages-1, int((r[0].Y-at.Y)*x.Width/at.W/(x.Height+officeGap))))
			}
			s, _, _ := strings.Cut(attr(a.Node, "style"), ";top:")
			s += ";top:" + x.U(a.Y+float64(page)*(x.Height+officeGap))
			if s != attr(a.Node, "style") {
				c.setStyleText(a.Node, s)
			}
		}
	}
	return c.mutationVersion != version
}

// officeSheets makes the sheets of paper below the text of a run, after n
// pages of others. first is what the document counts the first of them as.
func (c *Context) officeSheets(v *officeView, x *officeRun, n, first int) {
	var old []*html.Node
	for k := x.sheets.FirstChild; k != nil; k = x.sheets.FirstChild {
		old = append(old, k)
		x.sheets.RemoveChild(k)
	}
	if len(old) > 0 {
		c.queueMutation(mutationRecord{typ: "childList", target: x.sheets, removed: old})
	}
	paper := "white"
	if x.Background != "" {
		paper = x.Background
	}
	x.heads, x.feet = nil, nil
	var added []*html.Node
	make := func(parent *html.Node, style string, kids []*html.Node) *html.Node {
		e := newElement("div", "")
		setAttrRaw(e, "style", style)
		for _, k := range kids {
			e.AppendChild(k)
		}
		if parent != nil {
			parent.AppendChild(e)
		}
		return e
	}
	for i := range x.pages {
		s := make(nil, "position:absolute;z-index:-2;overflow:hidden;box-shadow:0 2px 6px #0006;left:0;width:100%;top:"+x.U(float64(i)*(x.Height+officeGap))+";height:"+x.U(x.Height)+";background:"+paper, nil)
		number := strconv.Itoa(n + i + 1)
		setAttrRaw(s, "id", "page="+number)
		setAttrRaw(s, "data-page", number)
		side := "position:absolute;z-index:0;left:" + x.U(x.Left) + ";right:" + x.U(x.Right) + ";"
		var parts [2]*html.Node
		for k := range parts {
			text, drawings := x.Header(c.resourceContext(), k == 1, i, first+i, v.total)
			for _, d := range drawings {
				s.AppendChild(d)
			}
			from, at := x.HeaderAt, "top:"+x.U(x.HeaderAt)
			if k == 1 {
				from, at = x.FooterAt, "bottom:"+x.U(x.FooterAt)
			}
			if len(text) > 0 {
				parts[k] = make(s, side+"display:flow-root;overflow-y:clip;max-height:"+x.U(x.Height/2-from)+";"+at, text)
				if i > 0 {
					// (read once)
					setAttrRaw(parts[k], "aria-hidden", "true")
				}
			}
		}
		x.heads, x.feet = append(x.heads, parts[0]), append(x.feet, parts[1])
		added = append(added, s)
	}
	c.officeStyle(x)
	c.officeAppend(v.doc, x.sheets, slices.Clip(added))
}
