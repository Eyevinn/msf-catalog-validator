package main

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Eyevinn/msf-catalog-validator/internal/validator"
)

const draft02String = "draft-02"

func newTestHandler(t *testing.T) http.Handler {
	t.Helper()
	engine, err := validator.New()
	if err != nil {
		t.Fatal(err)
	}
	return newHandler(engine)
}

// postForm submits the web UI form as a browser does: with an empty file part
// when no file is chosen.
func postForm(t *testing.T, h http.Handler, text, version string) string {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	for _, f := range [][2]string{{"text", text}, {"version", version}} {
		if err := mw.WriteField(f[0], f[1]); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := mw.CreateFormFile("catalog", ""); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/validate", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	return rec.Body.String()
}

func TestWebUISchemaSelector(t *testing.T) {
	h := newTestHandler(t)
	const doc = `{"version":"draft-01","tracks":[]}`
	const selected = `<option value="draft-02" selected>`
	const mismatch = `the catalog declares version`

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	for _, want := range []string{`<select name="version">`, `<option value="draft-01">`, `<option value="draft-02">`} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("form misses %q", want)
		}
	}

	page := postForm(t, h, doc, "")
	if !strings.Contains(page, "validated against draft-01") || strings.Contains(page, mismatch) {
		t.Errorf("without a selection the schema should follow the catalog's version")
	}

	page = postForm(t, h, doc, draft02String)
	for _, want := range []string{"validated against draft-02", mismatch, selected} {
		if !strings.Contains(page, want) {
			t.Errorf("page for a selected schema misses %q", want)
		}
	}
}

func TestValidateRawBodyVersion(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/validate?version=draft-02",
		strings.NewReader(`{"version":"draft-01","tracks":[]}`))
	req.Header.Set("Accept", "application/json")
	rec := httptest.NewRecorder()
	newTestHandler(t).ServeHTTP(rec, req)
	var report validator.Report
	if err := json.Unmarshal(rec.Body.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	if report.SchemaVersion != draft02String || len(report.Findings) != 1 {
		t.Errorf("validated against %q with findings %v; want draft-02 and one mismatch warning",
			report.SchemaVersion, report.Findings)
	}
}
