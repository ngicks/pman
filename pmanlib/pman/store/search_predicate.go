package store

import (
	"encoding"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"slices"
	"unicode/utf8"
)

// Predicate is one condition of a [SearchQuery]. Value accepts strings, bools,
// integers and finite floats, including named types of those kinds such as
// [model.EventType]. Types with their own JSON or text encoding are rejected.
type Predicate struct {
	Field  Field
	Op     Op
	Value  any
	Values []any
}

// Op is a predicate operator.
type Op string

const (
	// OpEq matches a value equal to Value. A JSON boolean never equals a number,
	// and text never equals a number.
	OpEq Op = "eq"
	// OpNe matches every value [OpEq] does not, including an absent one.
	OpNe Op = "ne"
	// OpExists matches a present, non-null value.
	OpExists Op = "exists"
	// OpNotExists matches an absent or null value.
	OpNotExists Op = "not_exists"
	// OpPrefix matches a string starting with the string Value, case-sensitively.
	OpPrefix Op = "prefix"
	// OpContains matches a string containing the string Value, case-sensitively.
	OpContains Op = "contains"
	// OpLt, OpLe, OpGt and OpGe compare numbers with numbers and strings with
	// strings (bytewise). A value of the other kind never matches.
	OpLt Op = "lt"
	OpLe Op = "le"
	OpGt Op = "gt"
	OpGe Op = "ge"
	// OpIn matches a value equal (as [OpEq]) to one of Values. Empty Values
	// matches nothing.
	OpIn Op = "in"
	// OpHas matches an array holding an element equal (as [OpEq]) to Value.
	OpHas Op = "has"
)

// Eq through Has build a [Predicate] with the matching [Op].

func Eq(f Field, v any) Predicate           { return Predicate{Field: f, Op: OpEq, Value: v} }
func Ne(f Field, v any) Predicate           { return Predicate{Field: f, Op: OpNe, Value: v} }
func Exists(f Field) Predicate              { return Predicate{Field: f, Op: OpExists} }
func NotExists(f Field) Predicate           { return Predicate{Field: f, Op: OpNotExists} }
func HasPrefix(f Field, s string) Predicate { return Predicate{Field: f, Op: OpPrefix, Value: s} }
func Contains(f Field, s string) Predicate  { return Predicate{Field: f, Op: OpContains, Value: s} }
func Lt(f Field, v any) Predicate           { return Predicate{Field: f, Op: OpLt, Value: v} }
func Le(f Field, v any) Predicate           { return Predicate{Field: f, Op: OpLe, Value: v} }
func Gt(f Field, v any) Predicate           { return Predicate{Field: f, Op: OpGt, Value: v} }
func Ge(f Field, v any) Predicate           { return Predicate{Field: f, Op: OpGe, Value: v} }
func In(f Field, vs ...any) Predicate       { return Predicate{Field: f, Op: OpIn, Values: vs} }
func Has(f Field, v any) Predicate          { return Predicate{Field: f, Op: OpHas, Value: v} }

func (p Predicate) validate() error {
	if err := p.Field.validate(); err != nil {
		return err
	}
	var allowed []valueKind
	switch p.Op {
	case OpExists, OpNotExists:
	case OpEq, OpNe, OpHas, OpIn:
		allowed = []valueKind{kindString, kindNumber, kindBool}
	case OpPrefix, OpContains:
		allowed = []valueKind{kindString}
	case OpLt, OpLe, OpGt, OpGe:
		allowed = []valueKind{kindString, kindNumber}
	default:
		return fmt.Errorf("unknown operator %q", p.Op)
	}
	if p.Op == OpHas && p.Field.doc == DocColumns {
		return fmt.Errorf("operator %q needs an array, and no column holds one", p.Op)
	}
	if p.Op != OpIn && p.Values != nil {
		return fmt.Errorf("operator %q takes no Values", p.Op)
	}
	switch {
	case p.Op == OpIn:
		if p.Value != nil {
			return fmt.Errorf("operator %q takes Values, not Value", p.Op)
		}
		for i, v := range p.Values {
			if err := checkValue(v, allowed); err != nil {
				return fmt.Errorf("operator %q: values[%d]: %w", p.Op, i, err)
			}
		}
	case allowed == nil:
		if p.Value != nil {
			return fmt.Errorf("operator %q takes no Value", p.Op)
		}
	default:
		if err := checkValue(p.Value, allowed); err != nil {
			return fmt.Errorf("operator %q: %w", p.Op, err)
		}
	}
	return nil
}

type valueKind string

const (
	kindString valueKind = "string"
	kindNumber valueKind = "number"
	kindBool   valueKind = "bool"
)

func checkValue(v any, allowed []valueKind) error {
	if v == nil {
		return errors.New("value is nil")
	}
	// The kind below must describe what json.Marshal emits, and a custom
	// encoding can change it, as model.Duration encodes an int64 as a string.
	switch v.(type) {
	case json.Marshaler, encoding.TextMarshaler:
		return fmt.Errorf("value type %T has a custom JSON encoding; pass its plain value", v)
	}
	rv := reflect.ValueOf(v)
	var kind valueKind
	switch rv.Kind() {
	case reflect.String:
		if !utf8.ValidString(rv.String()) {
			return fmt.Errorf("value %q is not valid UTF-8", rv.String())
		}
		kind = kindString
	case reflect.Bool:
		kind = kindBool
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		kind = kindNumber
	case reflect.Float32, reflect.Float64:
		if f := rv.Float(); math.IsNaN(f) || math.IsInf(f, 0) {
			return fmt.Errorf("value %v is not finite", f)
		}
		kind = kindNumber
	default:
		return fmt.Errorf("unsupported value type %T", v)
	}
	if slices.Contains(allowed, kind) {
		return nil
	}
	return fmt.Errorf("value of kind %s not allowed; want one of %v", kind, allowed)
}
