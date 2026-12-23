package main

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/PuerkitoBio/goquery"
	"github.com/mark3labs/mcp-go/mcp"
	"golang.org/x/net/html/charset"
)

// serve answers every request with body and contentType, and returns the call
// that runs a handler against it.
func serve(t *testing.T, contentType string, body []byte) func(h func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error), args map[string]any, out any) {
	t.Helper()
	srv := localTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", contentType)
		_, _ = w.Write(body)
	}))
	return func(h func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error), args map[string]any, out any) {
		t.Helper()
		if args == nil {
			args = map[string]any{}
		}
		args["url"] = srv.URL
		res, err := h(context.Background(), callRequest(args))
		if err != nil {
			t.Fatal(err)
		}
		text, isErr := resultText(t, res)
		if isErr {
			t.Fatalf("unexpected error: %s", text)
		}
		if err := json.Unmarshal([]byte(text), out); err != nil {
			t.Fatalf("not JSON: %v", err)
		}
	}
}

func TestPageText(t *testing.T) {
	for in, want := range map[string]string{
		"<h1>Precio total</h1><p>10 EUR</p>":                          "Precio total 10 EUR",
		"<table><tr><td>2024</td><td>15</td></tr><tr><td>x</td></tr>": "2024 15 x",
		"<ul><li>a</li><li>b</li></ul>":                               "a b",
		"uno<br>dos<br/>tres":                                         "uno dos tres",
		"<p><b>Hol</b>a, <a href=x>mun</a><span>do</span></p>":        "Hola, mundo",
		"H<sub>2</sub>O <!-- no -->  y\n\tm<sup>2</sup>":              "H2O y m2",
		"": "",
	} {
		doc, err := goquery.NewDocumentFromReader(strings.NewReader(in))
		if err != nil {
			t.Fatal(err)
		}
		if got := pageText(doc.Selection); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}

// A minified page has no white space between elements; every tool that returns
// text must still tell them apart.
func TestMinifiedPage(t *testing.T) {
	call := serve(t, "text/html; charset=utf-8", []byte(`<html><body><h1>Precio total</h1><p>10 EUR</p><a href="/x"><h3>Oferta</h3><p>hoy</p></a>`+
		`<table><tr><th>Dato</th><th>Valor</th></tr><tr><td>a<br>b</td><td>1</td></tr></table></body></html>`))

	var text textResult
	call(handleExtractText, nil, &text)
	if want := "Precio total 10 EUR Oferta hoy Dato Valor a b 1"; text.Text != want {
		t.Errorf("extract_text = %q, want %q", text.Text, want)
	}
	call(handleExtractText, map[string]any{"selector": "h1, p"}, &text)
	if want := "Precio total 10 EUR hoy"; text.Text != want {
		t.Errorf("extract_text with a selector = %q, want %q", text.Text, want)
	}
	var found searchResult
	call(handleSearchInPage, map[string]any{"query": "total 10"}, &found)
	if found.Count != 1 {
		t.Errorf("search_in_page found %d matches, want 1", found.Count)
	}
	var links linksResult
	call(handleExtractLinks, nil, &links)
	if len(links.Items) != 1 || links.Items[0].Text != "Oferta hoy" {
		t.Errorf("extract_links = %+v", links.Items)
	}
	var tables tableResult
	call(handleExtractTable, nil, &tables)
	if len(tables.Tables) != 1 || tables.Tables[0][0]["Dato"] != "a b" {
		t.Errorf("extract_table = %+v", tables.Tables)
	}
}

func TestExtractTableKeepsColumnsInPlace(t *testing.T) {
	call := serve(t, "text/html; charset=utf-8", []byte(`<body>
<table id="rows"><thead><tr><th>País</th><th>Población</th></tr></thead><tbody>
  <tr><th colspan="2">Europa</th></tr>
  <tr><th scope="row">España</th><td>48 M</td></tr></tbody></table>
<table id="corner"><tr><td></td><th>2023</th><th>2024</th></tr><tr><th>Ventas</th><td>1</td><td>2</td></tr></table>
<table id="same"><tr><th>Equipo</th><th>Goles</th><th>Goles</th></tr><tr><td>A</td><td>3</td><td>4</td><td>5</td></tr></table>
</body>`))
	for selector, want := range map[string]map[string]string{
		"#rows":   {"País": "España", "Población": "48 M"},
		"#corner": {"col0": "Ventas", "2023": "1", "2024": "2"},
		"#same":   {"Equipo": "A", "Goles": "3", "Goles_2": "4", "col3": "5"},
	} {
		var got tableResult
		call(handleExtractTable, map[string]any{"selector": selector}, &got)
		if len(got.Tables) != 1 || len(got.Tables[0]) != 1 {
			t.Errorf("%s: got %+v", selector, got.Tables)
			continue
		}
		gotJSON, _ := json.Marshal(got.Tables[0][0])
		wantJSON, _ := json.Marshal(want)
		if string(gotJSON) != string(wantJSON) {
			t.Errorf("%s: got %s, want %s", selector, gotJSON, wantJSON)
		}
	}
}

func encode(t *testing.T, label, text string) []byte {
	t.Helper()
	enc, _ := charset.Lookup(label)
	if enc == nil {
		t.Fatalf("unknown encoding %q", label)
	}
	out, err := enc.NewEncoder().Bytes([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestToUTF8(t *testing.T) {
	const text = "información, año, 10 €"
	padding := "<p>" + strings.Repeat("ascii ", 400) + "</p>"
	page := func(meta, body string) string {
		return "<html><head>" + meta + "</head><body>" + body + "</body></html>"
	}
	japanese := page("", "日本語のページ")

	for name, tc := range map[string]struct {
		contentType string
		body        []byte
		want        string // text the result must contain
	}{
		"header":                  {"text/html; charset=windows-1252", encode(t, "windows-1252", page("", text)), text},
		"iso-8859-1 header":       {"text/html; charset=ISO-8859-1", encode(t, "windows-1252", page("", text)), text},
		"meta charset":            {"text/html", encode(t, "windows-1252", page(`<meta charset="iso-8859-1">`, text)), text},
		"meta http-equiv":         {"text/html", encode(t, "windows-1251", page(`<meta http-equiv="Content-Type" content="text/html; charset=windows-1251">`, "Привет")), "Привет"},
		"nothing announced":       {"text/html", encode(t, "windows-1252", page("", text)), text},
		"shift_jis":               {"text/html; charset=Shift_JIS", encode(t, "shift_jis", japanese), "日本語"},
		"iso-2022-jp":             {"text/html; charset=iso-2022-jp", encode(t, "iso-2022-jp", japanese), "日本語"},
		"utf-16 without a mark":   {"text/html; charset=utf-16le", encode(t, "utf-16le", page("", "hello")), "hello"},
		"utf-16 with a mark":      {"text/html", append([]byte{0xff, 0xfe}, encode(t, "utf-16le", page("", text))...), text},
		"plain text":              {"text/plain; charset=iso-8859-1", encode(t, "windows-1252", text), text},
		"utf-8":                   {"text/html; charset=utf-8", []byte(page("", text)), text},
		"utf-8 not announced":     {"text/html", []byte(page("", padding+text)), text},
		"utf-8 announced as 1252": {"text/html; charset=windows-1252", []byte(page("", text)), text},
		"utf-8 with a bad byte":   {"text/html", []byte(page("", padding+text+"\xff")), text},
		"no content type":         {"", encode(t, "windows-1252", page("", text)), text},
	} {
		got := toUTF8(tc.body, tc.contentType)
		if !strings.Contains(string(got), tc.want) || strings.HasPrefix(string(got), "\ufeff") {
			t.Errorf("%s: got %q, want it to contain %q", name, got, tc.want)
		}
		if name != "utf-8 with a bad byte" && !utf8.Valid(got) {
			t.Errorf("%s: the result is not valid UTF-8", name)
		}
	}

	binary := []byte("\x89PNG\r\n\x1a\n\xff\xf3")
	for _, contentType := range []string{"image/png", "application/pdf", "application/json", ""} {
		if got := toUTF8(binary, contentType); string(got) != string(binary) {
			t.Errorf("%q content was changed: %q", contentType, got)
		}
	}
}

func TestAccentsOutsideUTF8(t *testing.T) {
	call := serve(t, "text/html; charset=iso-8859-1", encode(t, "windows-1252", "<html><body><p>Más información</p></body></html>"))
	var text textResult
	call(handleExtractText, nil, &text)
	if text.Text != "Más información" {
		t.Errorf("extract_text = %q", text.Text)
	}
	var found searchResult
	call(handleSearchInPage, map[string]any{"query": "información"}, &found)
	if found.Count != 1 {
		t.Errorf("search_in_page found %d matches, want 1", found.Count)
	}
}
