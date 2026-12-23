package main

import (
	"fmt"
	"strings"

	"github.com/PuerkitoBio/goquery"
	"github.com/kahz12/droidmcp/internal/core"
	"golang.org/x/net/html"
)

// inlineTags are the elements that run on with the text around them, so
// "<b>Hol</b>a" is one word. Any other element (paragraphs, cells, list items,
// <br>, …) starts and ends apart from its neighbours.
var inlineTags = map[string]bool{
	"a": true, "abbr": true, "acronym": true, "b": true, "bdi": true, "bdo": true,
	"big": true, "cite": true, "code": true, "data": true, "del": true, "dfn": true,
	"em": true, "font": true, "i": true, "ins": true, "kbd": true, "label": true,
	"mark": true, "nobr": true, "q": true, "rp": true, "rt": true, "ruby": true,
	"s": true, "samp": true, "small": true, "span": true, "strike": true,
	"strong": true, "sub": true, "sup": true, "time": true, "tt": true, "u": true,
	"var": true, "wbr": true,
}

// pageText returns the text of sel in one line, with single spaces between
// words. Unlike Selection.Text it puts a space where the page shows a break but
// the markup has none: "<td>2024</td><td>15</td>" is "2024 15" and not
// "202415".
func pageText(sel *goquery.Selection) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.TextNode {
			b.WriteString(n.Data)
			return
		}
		apart := n.Type == html.ElementNode && !inlineTags[n.Data]
		if apart {
			b.WriteByte(' ')
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
		if apart {
			b.WriteByte(' ')
		}
	}
	for _, n := range sel.Nodes {
		walk(n)
		b.WriteByte(' ')
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

// scopedText returns the text of what selector matches in doc, or of the whole
// page when selector is empty.
func scopedText(doc *goquery.Document, selector string) (string, error) {
	doc.Find("script, style, iframe, noscript").Remove()
	if selector != "" {
		sel := doc.Find(selector)
		if sel.Length() == 0 {
			return "", fmt.Errorf("selector %q matched nothing", selector)
		}
		return pageText(sel), nil
	}
	if text := pageText(doc.Find("body")); text != "" {
		return text, nil
	}
	// Pages without an explicit <body> still have text at the root.
	return pageText(doc.Selection), nil
}

// cellTexts returns the text of every cell in a row. A row often starts with a
// <th> that names it, and leaving that one out would shift the others.
func cellTexts(row *goquery.Selection) []string {
	return row.Find("th, td").Map(func(_ int, cell *goquery.Selection) string { return pageText(cell) })
}

// columnNames gives each of n columns its own key: its header, or "colN" (from
// 0) when it has none.
func columnNames(headers []string, n int) []string {
	names := make([]string, max(n, len(headers)))
	copy(names, headers)
	for i, name := range names {
		if name == "" {
			names[i] = fmt.Sprintf("col%d", i)
		}
	}
	return core.UniqueNames(names)
}
