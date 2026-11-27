package apimapping

import (
	"time"

	"agency/internal/api"
	"agency/internal/tracing"
)

func ToTraceAttrs(in []tracing.Attr) []api.TraceAttribute {
	out := make([]api.TraceAttribute, 0, len(in))
	for _, a := range in {
		out = append(out, api.TraceAttribute{Key: a.Key, Type: api.TraceAttributeType(a.Type), Value: a.Value})
	}
	return out
}

func ToTraceSpan(sp tracing.Span) api.TraceSpan {
	out := api.TraceSpan{
		TraceId: sp.TraceID, SpanId: sp.SpanID, Name: sp.Name, Kind: api.TraceSpanKind(sp.Kind), StartTime: time.Unix(0, sp.StartTime).UTC(),
		Status: api.TraceSpanStatus(sp.Status), Attributes: ToTraceAttrs(sp.Attributes),
	}
	if sp.ParentSpanID != "" {
		out.ParentSpanId = &sp.ParentSpanID
	}
	if sp.StatusMessage != "" {
		out.StatusMessage = &sp.StatusMessage
	}
	if sp.EndTime != nil {
		t := time.Unix(0, *sp.EndTime).UTC()
		out.EndTime = &t
	}
	if len(sp.Events) > 0 {
		evs := make([]api.TraceEvent, 0, len(sp.Events))
		for _, e := range sp.Events {
			ev := api.TraceEvent{Name: e.Name, Time: time.Unix(0, e.Time).UTC()}
			if len(e.Attributes) > 0 {
				a := ToTraceAttrs(e.Attributes)
				ev.Attributes = &a
			}
			evs = append(evs, ev)
		}
		out.Events = &evs
	}
	if len(sp.Links) > 0 {
		ls := make([]api.TraceLink, 0, len(sp.Links))
		for _, l := range sp.Links {
			link := api.TraceLink{TraceId: l.TraceID, SpanId: l.SpanID}
			if len(l.Attributes) > 0 {
				a := ToTraceAttrs(l.Attributes)
				link.Attributes = &a
			}
			ls = append(ls, link)
		}
		out.Links = &ls
	}
	return out
}

// FromTraceSpan maps an API span back to the tracing model, for the CLI.
func FromTraceSpan(sp api.TraceSpan) tracing.Span {
	out := tracing.Span{
		TraceID: sp.TraceId, SpanID: sp.SpanId, Name: sp.Name, Kind: string(sp.Kind), StartTime: sp.StartTime.UnixNano(),
		Status: string(sp.Status), Attributes: fromTraceAttrs(sp.Attributes),
	}
	if sp.ParentSpanId != nil {
		out.ParentSpanID = *sp.ParentSpanId
	}
	if sp.StatusMessage != nil {
		out.StatusMessage = *sp.StatusMessage
	}
	if sp.EndTime != nil {
		e := sp.EndTime.UnixNano()
		out.EndTime = &e
	}
	if sp.Events != nil {
		for _, e := range *sp.Events {
			ev := tracing.Event{Name: e.Name, Time: e.Time.UnixNano()}
			if e.Attributes != nil {
				ev.Attributes = fromTraceAttrs(*e.Attributes)
			}
			out.Events = append(out.Events, ev)
		}
	}
	if sp.Links != nil {
		for _, l := range *sp.Links {
			link := tracing.Link{TraceID: l.TraceId, SpanID: l.SpanId}
			if l.Attributes != nil {
				link.Attributes = fromTraceAttrs(*l.Attributes)
			}
			out.Links = append(out.Links, link)
		}
	}
	return out
}

func fromTraceAttrs(in []api.TraceAttribute) []tracing.Attr {
	out := make([]tracing.Attr, 0, len(in))
	for _, a := range in {
		v := a.Value
		if f, ok := v.(float64); ok && a.Type == "int" {
			v = int64(f)
		}
		out = append(out, tracing.Attr{Key: a.Key, Type: string(a.Type), Value: v})
	}
	return out
}
