package main

import (
	"bytes"
	"mime"
	"net/http"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/html/charset"
)

// toUTF8 converts the body of a text page to UTF-8, which is what the HTML
// parser and the JSON results assume. Bytes in any other encoding would each
// become U+FFFD, and "información" could not be read or searched for. The
// encoding comes from the Content-Type header, a byte order mark or the page's
// <meta>, as in a browser. Other content (images, PDF, JSON) is left alone.
func toUTF8(body []byte, contentType string) []byte {
	if contentType == "" {
		// Only the type: the charset DetectContentType adds is a guess.
		contentType, _, _ = strings.Cut(http.DetectContentType(body), ";")
	}
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		mediaType, _, _ = strings.Cut(contentType, ";")
		mediaType = strings.ToLower(strings.TrimSpace(mediaType))
	}
	switch mediaType {
	case "text/html", "application/xhtml+xml", "text/plain":
	default:
		return body
	}

	enc, name, certain := charset.DetermineEncoding(body, contentType)
	switch name {
	case "utf-8":
		return body
	case "utf-16le", "utf-16be", "iso-2022-jp":
		// Text in these can look like valid UTF-8, so the checks below say
		// nothing about it.
	default:
		// Pages often announce an old encoding and send UTF-8. Accented text in
		// any other encoding is practically never valid UTF-8.
		if utf8.Valid(body) {
			return body
		}
		// windows-1252 is also the answer when the page announces nothing and its
		// first kilobyte is ASCII. A UTF-8 page with a few invalid bytes further
		// on must not be read as that.
		if name == "windows-1252" && !certain && mostlyUTF8(body) {
			return body
		}
	}
	out, err := enc.NewDecoder().Bytes(body)
	if err != nil {
		return body
	}
	return bytes.TrimPrefix(out, []byte("\ufeff"))
}

// mostlyUTF8 reports whether b has more well-formed multi-byte characters than
// invalid bytes.
func mostlyUTF8(b []byte) bool {
	good, bad := 0, 0
	for len(b) > 0 {
		r, size := utf8.DecodeRune(b)
		switch {
		case r == utf8.RuneError && size == 1:
			bad++
		case size > 1:
			good++
		}
		b = b[size:]
	}
	return good > bad
}
