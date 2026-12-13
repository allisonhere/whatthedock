package ui

import "testing"

func TestSanitizePathSegmentRejectsDotSegments(t *testing.T) {
	for _, in := range []string{".", "..", "/..", "/../", " .. ", "/./"} {
		if got := sanitizePathSegment(in); got == "." || got == ".." {
			t.Fatalf("sanitizePathSegment(%q) = %q, want a safe segment", in, got)
		}
	}
	if got := sanitizePathSegment("/data/movies"); got != "data-movies" {
		t.Fatalf("regular value changed: %q", got)
	}
}
