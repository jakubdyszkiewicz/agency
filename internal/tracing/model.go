package tracing

import (
	"encoding/json"
	"fmt"

	"go.opentelemetry.io/otel/attribute"
)

// Attr is a typed key-value as stored and returned.
type Attr struct {
	Key   string `json:"key"`
	Type  string `json:"type"`
	Value any    `json:"value"`
}

// Event is a point-in-time fact inside a span.
type Event struct {
	Name       string `json:"name"`
	Time       int64  `json:"time"` // Unix ns
	Attributes []Attr `json:"attributes,omitempty"`
}

// Link refers to another span.
type Link struct {
	TraceID    string `json:"trace_id"`
	SpanID     string `json:"span_id"`
	Attributes []Attr `json:"attributes,omitempty"`
}

// Span is one stored span. EndTime is nil while the span is running.
type Span struct {
	TraceID       string
	SpanID        string
	ParentSpanID  string
	TicketID      int64
	Name          string
	Kind          string
	StartTime     int64
	EndTime       *int64
	Status        string
	StatusMessage string
	Attributes    []Attr
	Events        []Event
	Links         []Link
}

func attrsFrom(kvs []attribute.KeyValue) []Attr {
	out := make([]Attr, 0, len(kvs))
	for _, kv := range kvs {
		if string(kv.Key) == KeyTicketID || string(kv.Key) == KeyDeferred || string(kv.Key) == KeyDiscard || string(kv.Key) == KeyPrevError {
			continue
		}
		out = append(out, attrFrom(kv))
	}
	return out
}

func attrFrom(kv attribute.KeyValue) Attr {
	a := Attr{Key: string(kv.Key)}
	switch kv.Value.Type() {
	case attribute.BOOL:
		a.Type, a.Value = "bool", kv.Value.AsBool()
	case attribute.INT64:
		a.Type, a.Value = "int", kv.Value.AsInt64()
	case attribute.FLOAT64:
		a.Type, a.Value = "double", kv.Value.AsFloat64()
	case attribute.STRING:
		a.Type, a.Value = "string", kv.Value.AsString()
	case attribute.BOOLSLICE:
		a.Type, a.Value = "bool_array", kv.Value.AsBoolSlice()
	case attribute.INT64SLICE:
		a.Type, a.Value = "int_array", kv.Value.AsInt64Slice()
	case attribute.FLOAT64SLICE:
		a.Type, a.Value = "double_array", kv.Value.AsFloat64Slice()
	case attribute.STRINGSLICE:
		a.Type, a.Value = "string_array", kv.Value.AsStringSlice()
	default:
		a.Type, a.Value = "string", kv.Value.String()
	}
	return a
}

// String returns the attribute's value as text, for display.
func (a Attr) String() string {
	if s, ok := a.Value.(string); ok {
		return s
	}
	b, _ := json.Marshal(a.Value)
	return string(b)
}

// Attr returns the attribute with key, if present.
func (s Span) Attr(key string) (Attr, bool) {
	for _, a := range s.Attributes {
		if a.Key == key {
			return a, true
		}
	}
	return Attr{}, false
}

func mustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return "[]"
	}
	return string(b)
}

func kindName(k int) string {
	switch k {
	case 2:
		return "server"
	case 3:
		return "client"
	case 4:
		return "producer"
	case 5:
		return "consumer"
	}
	return "internal"
}

var _ = fmt.Sprintf
