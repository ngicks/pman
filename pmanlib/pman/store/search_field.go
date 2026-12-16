package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"unicode/utf8"
)

// Field addresses one value of a command: a path into a document. Build it with
// [ConfigField], [StateField] or [ColumnField] and extend it with [Field.Key]
// and [Field.Index]. Keys are matched literally; dots, quotes, brackets and
// other characters carry no path syntax.
type Field struct {
	doc  Doc
	path []pathElem
}

// Doc names the document a [Field] path resolves against.
type Doc string

const (
	// DocConfig is the command's [model.CommandConfig] JSON.
	DocConfig Doc = "config"
	// DocState is the command's [model.CommandState] JSON.
	DocState Doc = "state"
	// DocColumns is the plain columns, addressed by [ColumnField].
	DocColumns Doc = "columns"
)

// Column names a plain column of a command row.
type Column string

const (
	ColumnID        Column = "id"
	ColumnName      Column = "name"
	ColumnState     Column = "state"
	ColumnExitCode  Column = "exit_code"
	ColumnCreatedAt Column = "created_at"
)

// ConfigField addresses the config JSON value at the given object keys, such as
// ConfigField("labels", "pman.compose.project").
func ConfigField(keys ...string) Field { return Field{doc: DocConfig}.keys(keys) }

// StateField addresses the state JSON value at the given object keys.
func StateField(keys ...string) Field { return Field{doc: DocState}.keys(keys) }

// ColumnField addresses a plain column.
func ColumnField(c Column) Field { return Field{doc: DocColumns}.Key(string(c)) }

// Key returns f extended by the object key k.
func (f Field) Key(k string) Field {
	// Clip so that two fields extended from one base never share a backing array.
	return Field{doc: f.doc, path: append(slices.Clip(f.path), pathElem{key: k})}
}

// Index returns f extended by the array index i.
func (f Field) Index(i int) Field {
	return Field{doc: f.doc, path: append(slices.Clip(f.path), pathElem{index: i, isIndex: true})}
}

// Doc returns the document f resolves against.
func (f Field) Doc() Doc { return f.doc }

type pathElem struct {
	key     string
	index   int
	isIndex bool
}

func (f Field) keys(keys []string) Field {
	for _, k := range keys {
		f = f.Key(k)
	}
	return f
}

// jsonPath renders f as an SQLite JSON path. Every key is emitted as a quoted
// label holding the key's JSON string encoding, which SQLite decodes before
// comparing; an unquoted label would give '.', '[' and '"' path meaning.
func (f Field) jsonPath() string {
	var b bytes.Buffer
	b.WriteByte('$')
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	for _, e := range f.path {
		if e.isIndex {
			b.WriteByte('[')
			b.WriteString(strconv.Itoa(e.index))
			b.WriteByte(']')
			continue
		}
		b.WriteByte('.')
		// Encoding a string cannot fail.
		_ = enc.Encode(e.key)
		b.Truncate(b.Len() - 1) // drop the newline Encode appends
	}
	return b.String()
}

func (f Field) validate() error {
	switch f.doc {
	case DocConfig, DocState:
		if len(f.path) == 0 {
			return fmt.Errorf("%s field has an empty path", f.doc)
		}
	case DocColumns:
		if len(f.path) != 1 || f.path[0].isIndex {
			return errors.New("column field must name exactly one column")
		}
		switch Column(f.path[0].key) {
		case ColumnID, ColumnName, ColumnState, ColumnExitCode, ColumnCreatedAt:
		default:
			return fmt.Errorf("unknown column %q", f.path[0].key)
		}
	case "":
		return errors.New("field is unset")
	default:
		return fmt.Errorf("unknown document %q", f.doc)
	}
	for _, e := range f.path {
		if e.isIndex {
			if e.index < 0 {
				return fmt.Errorf("negative array index %d", e.index)
			}
			continue
		}
		// json.Marshal would replace invalid bytes with U+FFFD and silently
		// address a different key.
		if !utf8.ValidString(e.key) {
			return fmt.Errorf("key %q is not valid UTF-8", e.key)
		}
	}
	return nil
}
