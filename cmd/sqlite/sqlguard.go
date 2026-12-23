package main

import (
	"errors"
	"strings"
)

// errFileAccessSQL is returned for statements that make SQLite open or create a
// file whose path comes from the SQL text itself. Every other path in this
// server goes through securePath, so these statements would bypass
// DROIDMCP_ROOT.
var errFileAccessSQL = errors.New("ATTACH and VACUUM INTO are not allowed: they read or write files outside the root confinement")

// utf8BOM is U+FEFF, the byte order mark, in UTF-8.
const utf8BOM = "\xef\xbb\xbf"

// rejectFileAccessSQL scans every statement in sqlText and rejects ATTACH and
// VACUUM ... INTO. It applies to query and export_csv as well as execute: the
// driver runs stacked statements even on a mode=ro handle, and ATTACH can read
// any database file while VACUUM INTO can write a copy of the database
// anywhere.
//
// The scan follows SQLite's own lexing (quoted strings and identifiers,
// comments, ';' separators, byte order marks, a NUL ending the text) so a keyword hidden after a
// comment or a quoted ';' is still found at the start of its statement.
//
// This is deliberately a statement scan and not SQLITE_LIMIT_ATTACHED=0 on the
// connection: SQLite implements every VACUUM (with or without INTO) through an
// internal ATTACH, so that limit would also break plain VACUUM maintenance.
func rejectFileAccessSQL(sqlText string) error {
	var first string // first word of the current statement
	sawInto := false // VACUUM statement has an INTO clause

	endStatement := func() error {
		if first == "VACUUM" && sawInto {
			return errFileAccessSQL
		}
		first, sawInto = "", false
		return nil
	}
	onWord := func(w string) error {
		if first == "" {
			first = w
			if first == "ATTACH" {
				return errFileAccessSQL
			}
			return nil
		}
		if first == "VACUUM" && w == "INTO" {
			sawInto = true
		}
		return nil
	}

	for i := 0; i < len(sqlText); {
		kind, end := nextToken(sqlText, i)
		switch kind {
		case tokenEnd:
			return endStatement()
		case tokenSemicolon:
			if err := endStatement(); err != nil {
				return err
			}
		case tokenQuoted:
			if first == "" {
				// A quoted token cannot be a keyword; mark the statement as
				// started so a later ATTACH in the same statement is not
				// taken for its first word.
				first = "\x00"
			}
		case tokenWord:
			if err := onWord(strings.ToUpper(sqlText[i:end])); err != nil {
				return err
			}
		}
		i = end
	}
	return endStatement()
}

// soleStatement returns sqlText without its closing ';' and whatever follows
// it, when that is only blanks and comments. ok is false for a text that holds
// more than one statement.
func soleStatement(sqlText string) (stmt string, ok bool) {
	end := -1
	for i := 0; i < len(sqlText); {
		kind, next := nextToken(sqlText, i)
		if kind == tokenEnd || kind == tokenSemicolon {
			if end < 0 {
				end = i
			}
			if kind == tokenEnd {
				break
			}
		} else if kind != tokenBlank && end >= 0 {
			return "", false
		}
		i = next
	}
	if end < 0 {
		end = len(sqlText)
	}
	return sqlText[:end], true
}

type tokenKind int

const (
	tokenEnd       tokenKind = iota // SQLite reads nothing from here on
	tokenBlank                      // white space, a comment or a byte order mark
	tokenSemicolon                  // ends a statement
	tokenQuoted                     // a quoted string or identifier
	tokenWord                       // a keyword, bare identifier or number
	tokenOther                      // punctuation
)

// nextToken returns the kind of the token that starts at s[i] and the index
// just past it.
func nextToken(s string, i int) (kind tokenKind, end int) {
	c := s[i]
	switch {
	case c == 0:
		// SQLite stops at the first NUL byte.
		return tokenEnd, len(s)
	case c == ';':
		return tokenSemicolon, i + 1
	case isSpaceByte(c):
		return tokenBlank, i + 1
	case strings.HasPrefix(s[i:], "--"):
		for i < len(s) && s[i] != '\n' {
			i++
		}
		return tokenBlank, i
	case strings.HasPrefix(s[i:], "/*"):
		n := strings.Index(s[i+2:], "*/")
		if n < 0 {
			return tokenEnd, len(s)
		}
		return tokenBlank, i + 2 + n + 2
	case c == '\'' || c == '"' || c == '`':
		return tokenQuoted, skipQuoted(s, i, c)
	case c == '[':
		n := strings.IndexByte(s[i+1:], ']')
		if n < 0 {
			return tokenEnd, len(s)
		}
		return tokenQuoted, i + n + 2
	case strings.HasPrefix(s[i:], utf8BOM):
		// Between tokens SQLite reads a byte order mark as a space. Inside a word
		// it is an ordinary identifier character, which the case below covers.
		return tokenBlank, i + len(utf8BOM)
	case isWordByte(c):
		for i < len(s) && isWordByte(s[i]) {
			i++
		}
		return tokenWord, i
	default:
		return tokenOther, i + 1
	}
}

// skipQuoted returns the index just past a quoted string or identifier that
// starts at s[i], where a doubled quote character is an escaped quote.
func skipQuoted(s string, i int, quote byte) int {
	for i++; i < len(s); i++ {
		if s[i] != quote {
			continue
		}
		if i+1 < len(s) && s[i+1] == quote {
			i++
			continue
		}
		return i + 1
	}
	return len(s)
}

// isWordByte reports whether b can be part of an SQL keyword or bare
// identifier. Bytes >= 0x80 are treated as identifier characters, as SQLite
// does for UTF-8.
func isWordByte(b byte) bool {
	return b == '_' || b == '$' || (b >= '0' && b <= '9') || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b >= 0x80
}
