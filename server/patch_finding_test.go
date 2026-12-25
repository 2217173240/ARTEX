package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// PATCH /api/exploration/findings/{id} must validate every supplied field
// before touching the database. Manager.pg is nil here so any write panics.
func TestPatchFindingValidatesEveryFieldBeforeWriting(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"valid status, bad severity", `{"status":"confirmed","severity":"bogus"}`},
		{"bad status, valid severity", `{"status":"bogus","severity":"high"}`},
		{"valid status, NUL in name", `{"status":"confirmed","name":"a\u0000b"}`},
		{"valid severity, NUL in vulnclass", `{"severity":"high","vulnclass":"xss\u0000"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := &Server{m: &Manager{}}
			req := httptest.NewRequest(http.MethodPatch, "/api/exploration/findings/7", strings.NewReader(tc.body))
			req.SetPathValue("id", "7")
			rec := httptest.NewRecorder()
			wrote := func() (panicked any) {
				defer func() { panicked = recover() }()
				s.patchFinding(rec, req)
				return nil
			}()
			if wrote != nil {
				t.Fatalf("handler reached database before rejecting invalid field: %v", fmt.Sprint(wrote))
			}
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
			}
		})
	}
}

func TestPatchFindingRequestValidation(t *testing.T) {
	cases := []struct {
		name string
		body string
		want int
	}{
		{"bad json", `{`, http.StatusBadRequest},
		{"nothing to update", `{}`, http.StatusBadRequest},
		{"unknown status", `{"status":"nope"}`, http.StatusBadRequest},
		{"unknown severity", `{"severity":"bogus"}`, http.StatusBadRequest},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := &Server{m: &Manager{}}
			req := httptest.NewRequest(http.MethodPatch, "/api/exploration/findings/7", strings.NewReader(tc.body))
			req.SetPathValue("id", "7")
			rec := httptest.NewRecorder()
			s.patchFinding(rec, req)
			if rec.Code != tc.want {
				t.Fatalf("status = %d, want %d: %s", rec.Code, tc.want, rec.Body.String())
			}
		})
	}
}
