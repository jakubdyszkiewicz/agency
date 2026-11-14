package server

import "testing"

func TestRequestSpanStatus(t *testing.T) {
	for status, want := range map[int]spanOutcome{200: spanOK, 201: spanOK, 302: spanOK, 400: spanUnset, 403: spanUnset, 404: spanUnset, 409: spanUnset, 422: spanUnset, 500: spanError, 502: spanError, 503: spanError} {
		if got := requestSpanStatus(status); got != want {
			t.Errorf("status %d: got %v, want %v", status, got, want)
		}
	}
}
