package validator

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const draft02 = "draft-02"

func newEngine(t *testing.T) *Engine {
	t.Helper()
	e, err := New()
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return e
}

func validateFile(t *testing.T, e *Engine, path string) *Report {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	r, _ := e.Validate(data, "")
	return r
}

// errorRules returns the set of spec references attached to error findings.
func errorRules(r *Report) map[string]bool {
	out := map[string]bool{}
	for _, f := range r.Findings {
		if f.Severity == SeverityError {
			out[f.Rule] = true
		}
	}
	return out
}

func TestValidFixtures(t *testing.T) {
	e := newEngine(t)
	files, _ := filepath.Glob("../../testdata/valid/*.json")
	if len(files) == 0 {
		t.Fatal("no valid fixtures found")
	}
	for _, f := range files {
		t.Run(filepath.Base(f), func(t *testing.T) {
			r := validateFile(t, e, f)
			if !r.Valid {
				for _, fi := range r.Findings {
					if fi.Severity == SeverityError {
						t.Errorf("unexpected error: %s at %s (%s)", fi.Message, fi.Path, fi.Rule)
					}
				}
			}
		})
	}
}

func TestInvalidFixtures(t *testing.T) {
	// Each fixture must be reported NOT compliant and must contain at least the
	// listed rules among its error findings.
	cases := map[string][]string{
		"audio_missing_samplerate.json": {"MSF 5.2.28", "MSF 5.2.4", "MSF 5.2.18", "MSF 5.2.5"},
		"bad_initref.json":              {"MSF 5.2.13"},
		"bad_cpref.json":                {"CMSF 4.1.2"},
		"latency_and_buffers.json":      {"MSF 5.2.8"},
		"trackduration_when_live.json":  {"MSF 5.2.35"},
		"duplicate_name.json":           {"MSF 5.2.3"},
		"delta_with_version.json":       {"MSF 5.3"},
		"locmaf_bad_version.json":       {"LOCMAF 5"},
		// draft-02
		"draft02_delta_root_fields.json":  {"MSF 5.3", "MSF 5.1.2", "MSF 5.2.34"},
		"draft02_required_fields.json":    {"MSF 5.2.21", "MSF 5.2.33", "MSF 5.2.8", "MSF 5.2.15", "MSF 5.2.14", "MSF 5.2.39"},
		"draft02_names.json":              {"MSF 5.2.2", "MSF 5.2.3", "MSF 5.2.34"},
		"draft02_depends.json":            {"MSF 5.2.15"},
		"draft02_group_consistency.json":  {"MSF 5.2.9", "MSF 5.2.45"},
		"draft02_packaging_metadata.json": {"MSF 5.2.5", "LOCMAF 5"},
		"draft02_publish_tracks.json":     {"MSF 9.4", "MSF 10.4"},
		"draft02_template_initdata.json":  {"MSF 5.2.16", "MSF 5.1.7"},
		// The findings of the draft02_cmsf_*.json fixtures are checked in cmsf_test.go.
	}
	e := newEngine(t)
	for name, wantRules := range cases {
		t.Run(name, func(t *testing.T) {
			r := validateFile(t, e, filepath.Join("../../testdata/invalid", name))
			if r.Valid {
				t.Fatalf("expected NOT compliant, got compliant")
			}
			got := errorRules(r)
			for _, rule := range wantRules {
				if !got[rule] {
					t.Errorf("missing expected error rule %q; got findings:\n%s", rule, r.Text())
				}
			}
		})
	}
}

// findingFor returns the first error finding at the given path.
func findingFor(r *Report, path string) (Finding, bool) {
	for _, f := range r.Findings {
		if f.Severity == SeverityError && f.Path == path {
			return f, true
		}
	}
	return Finding{}, false
}

// TestEnumMessagesListAllowedValues checks that a value rejected by a
// closed-disjunction field is reported together with the values the schema
// permits, rather than a bare "not permitted" message.
func TestEnumMessagesListAllowedValues(t *testing.T) {
	e := newEngine(t)
	const lead = "allowed values:"
	cases := []struct {
		name, file string
		doc        string // inline catalog, used when file is empty
		path       string
		want       []string // substrings that must all appear in the message
	}{
		{name: "packaging", file: "../../examples/invalid.json", path: "tracks[1].packaging",
			want: []string{lead, `"loc"`, `"cmaf"`, `"locmaf"`, `"catalog"`}},
		{name: "op draft-01", file: "../../testdata/invalid/delta_with_version.json", path: "deltaUpdate[0].op",
			want: []string{lead, `"add"`, `"remove"`, `"clone"`}},
		{name: "op draft-02", path: "deltaUpdate[0].op",
			doc:  `{"generatedAt":1,"deltaUpdate":[{"op":"rename","tracks":[{"name":"x"}]}]}`,
			want: []string{lead, `"add"`, `"remove"`, `"clone"`, `"update"`}},
		{name: "cipherSuite", path: "tracks[0].cipherSuite",
			doc: `{"version":"draft-02","tracks":[{"name":"x","packaging":"loc","isLive":true,` +
				`"encryptionScheme":"moq-secure-objects","cipherSuite":"rot13"}]}`,
			want: []string{lead, `"aes-128-gcm-sha256"`}},
		{name: "initData type", path: "initDataList[0].type",
			doc:  `{"version":"draft-02","tracks":[],"initDataList":[{"id":"i","type":"url","data":"x"}]}`,
			want: []string{lead, `"inline"`, `"track-property"`, `"object-property"`}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var r *Report
			if tc.file != "" {
				r = validateFile(t, e, tc.file)
			} else {
				r, _ = e.Validate([]byte(tc.doc), "")
			}
			f, ok := findingFor(r, tc.path)
			if !ok {
				t.Fatalf("no error finding at %s; got:\n%s", tc.path, r.Text())
			}
			for _, want := range tc.want {
				if !strings.Contains(f.Message, want) {
					t.Errorf("message %q missing %q", f.Message, want)
				}
			}
		})
	}
}

func TestLOCMAFCatalog(t *testing.T) {
	// Real catalogs mixing cmaf and locmaf tracks must validate clean: LOCMAF
	// 0.3 (locmafVersion) in a draft-01 catalog, and LOCMAF 0.4
	// (packagingMetadata "version=0.4") in a draft-01 or draft-02 catalog.
	e := newEngine(t)
	for _, f := range []string{"catalog", "catalog_0.4_draft-01.json", "catalog_0.4_draft-02.json"} {
		t.Run(f, func(t *testing.T) {
			r := validateFile(t, e, filepath.Join("../../testdata/locmaf", f))
			if !r.Valid || len(r.Findings) > 0 {
				t.Errorf("expected LOCMAF catalog to be compliant without findings; got:\n%s", r.Text())
			}
		})
	}

	t.Run("locmafVersion in a draft-02 catalog", func(t *testing.T) {
		// draft-02 replaces locmafVersion with packagingMetadata: the old field
		// is flagged, and the missing packagingMetadata is an error.
		data, err := os.ReadFile("../../testdata/locmaf/catalog")
		if err != nil {
			t.Fatal(err)
		}
		r, _ := e.Validate(data, draft02)
		if r.Valid {
			t.Fatalf("expected a LOCMAF 0.3 catalog to fail against draft-02")
		}
		var sawReplaced bool
		for _, f := range r.Findings {
			if f.Severity == SeverityWarning && strings.Contains(f.Message, "locmafVersion was replaced") {
				sawReplaced = true
			}
		}
		if !sawReplaced {
			t.Errorf("expected a warning that locmafVersion was replaced; got:\n%s", r.Text())
		}
	})
}

func TestMSF02Examples(t *testing.T) {
	// Every catalog example of draft-ietf-moq-msf-02 Section 5.6 must validate
	// without errors.
	e := newEngine(t)
	files, _ := filepath.Glob("../../testdata/msf-02-examples/*.json")
	if len(files) != 18 {
		t.Fatalf("found %d examples, want 18", len(files))
	}
	for _, f := range files {
		t.Run(filepath.Base(f), func(t *testing.T) {
			r := validateFile(t, e, f)
			if r.SchemaVersion != draft02 {
				t.Errorf("validated against %q, want %s", r.SchemaVersion, draft02)
			}
			if !r.Valid {
				t.Errorf("expected compliant; got:\n%s", r.Text())
			}
		})
	}
}

func TestFieldTypoWarning(t *testing.T) {
	e := newEngine(t)
	r := validateFile(t, e, "../../testdata/invalid/field_typo.json")

	// The camelCase "sampleRate" should be flagged as a typo for "samplerate"...
	var sawTypo, sawCustom bool
	for _, f := range r.Findings {
		if f.Severity == SeverityWarning && strings.Contains(f.Message, `did you mean "samplerate"`) {
			sawTypo = true
		}
		if strings.Contains(f.Message, "com.example-tier") {
			sawCustom = true
		}
	}
	if !sawTypo {
		t.Errorf("expected a 'did you mean samplerate' warning; got:\n%s", r.Text())
	}
	// ...while the reverse-DNS custom field must not be flagged at all.
	if sawCustom {
		t.Errorf("namespaced custom field should not be flagged; got:\n%s", r.Text())
	}
	// And the missing correct samplerate is still an error.
	if !errorRules(r)["MSF 5.2.28"] {
		t.Errorf("expected missing-samplerate error; got:\n%s", r.Text())
	}
}

// TestDRMSystemFields checks the CMSF drmSystem fields: the Authorization URL
// is authzURL (as DASH-IF's Authzurl), authURL is flagged as a wrong name, and
// errors inside a URL object cite the section of that field.
func TestDRMSystemFields(t *testing.T) {
	e := newEngine(t)
	catalog := func(version, drmSystem string) []byte {
		return []byte(`{"version":"` + version + `","generatedAt":1,"tracks":[{"name":"v","packaging":"cmaf",` +
			`"isLive":true,"role":"video","codec":"avc1.64001f","framerate":25,"bitrate":1000000,"width":1280,"height":720,` +
			`"initRef":"i","contentProtectionRefIDs":["1"]}],` +
			`"initDataList":[{"id":"i","type":"inline","data":"AAAA"}],` +
			`"contentProtections":[{"refID":"1","defaultKID":["01234567-89ab-cdef-0123-456789abcdef"],` +
			`"scheme":"cbcs","drmSystem":` + drmSystem + `}]}`)
	}
	const systemID = `"systemID":"edef8ba9-79d6-4ace-a3c8-27dcd51d21ed"`
	const dsPath = "contentProtections[0].drmSystem"

	for _, tc := range []struct{ version, rule string }{
		{draft01, "CMSF 4.1.1.4.4"},
		{draft02, "CMSF 5.2.1.4.4"},
	} {
		t.Run(tc.version+" authzURL", func(t *testing.T) {
			r, _ := e.Validate(catalog(tc.version, `{`+systemID+`,"authzURL":{"url":"https://a.example/authz"}}`), "")
			if !r.Valid || len(r.Findings) > 0 {
				t.Errorf("expected no findings; got:\n%s", r.Text())
			}
		})
		t.Run(tc.version+" authURL", func(t *testing.T) {
			r, _ := e.Validate(catalog(tc.version, `{`+systemID+`,"authURL":{"url":"https://a.example/authz"}}`), "")
			var found bool
			for _, f := range r.Findings {
				if f.Severity == SeverityWarning && f.Path == dsPath+".authURL" &&
					strings.Contains(f.Message, `"authzURL"`) && f.Rule == tc.rule {
					found = true
				}
			}
			if !found {
				t.Errorf("expected a warning pointing authURL to authzURL (%s); got:\n%s", tc.rule, r.Text())
			}
		})
		t.Run(tc.version+" authzURL without url", func(t *testing.T) {
			r, _ := e.Validate(catalog(tc.version, `{`+systemID+`,"authzURL":{}}`), "")
			f, ok := findingFor(r, dsPath+".authzURL.url")
			if !ok || f.Rule != tc.rule {
				t.Errorf("expected an error at %s.authzURL.url citing %s; got:\n%s", dsPath, tc.rule, r.Text())
			}
		})
	}

	t.Run("case typo", func(t *testing.T) {
		r, _ := e.Validate(catalog(draft02, `{`+systemID+`,"laUrl":{"url":"https://l.example"}}`), "")
		var found bool
		for _, f := range r.Findings {
			if f.Severity == SeverityWarning && strings.Contains(f.Message, `did you mean "laURL"`) {
				found = true
			}
		}
		if !found {
			t.Errorf(`expected a 'did you mean "laURL"' warning; got:`+"\n%s", r.Text())
		}
	})
}

func TestVersionDispatch(t *testing.T) {
	e := newEngine(t)

	t.Run("legacy version 1 is now rejected", func(t *testing.T) {
		// The examples used to carry "version": "1"; per Section 5.1.1 the
		// normative form is "draft-XX", so "1" is no longer accepted.
		r, _ := e.Validate([]byte(`{"version":"1","tracks":[]}`), "")
		if r.Valid {
			t.Errorf("expected legacy version \"1\" to be rejected")
		}
		if !errorRules(r)["MSF 5.1.1"] {
			t.Errorf("expected MSF 5.1.1 error for legacy version; got:\n%s", r.Text())
		}
	})

	for _, version := range []string{"draft-01", "draft-02"} {
		t.Run(version+" is accepted", func(t *testing.T) {
			r, _ := e.Validate([]byte(`{"version":"`+version+`","tracks":[]}`), "")
			if r.SchemaVersion != version {
				t.Errorf("schemaVersion = %q, want %s", r.SchemaVersion, version)
			}
			if !r.Valid {
				t.Errorf("expected %s empty catalog to be valid; got:\n%s", version, r.Text())
			}
		})
	}

	t.Run("delta update uses the latest schema", func(t *testing.T) {
		r, _ := e.Validate([]byte(`{"generatedAt":1,"deltaUpdate":[{"op":"remove","tracks":[{"name":"x"}]}]}`), "")
		if r.SchemaVersion != draft02 {
			t.Errorf("schemaVersion = %q, want %s", r.SchemaVersion, draft02)
		}
		if !r.Valid {
			t.Errorf("expected delta update to be valid; got:\n%s", r.Text())
		}
	})

	t.Run("forced draft-01 delta needs no generatedAt", func(t *testing.T) {
		doc := []byte(`{"deltaUpdate":[{"op":"remove","tracks":[{"name":"x"}]}]}`)
		if r, _ := e.Validate(doc, "draft-01"); !r.Valid {
			t.Errorf("expected draft-01 delta without generatedAt to be valid; got:\n%s", r.Text())
		}
		if r, _ := e.Validate(doc, ""); r.Valid {
			t.Errorf("expected draft-02 delta without generatedAt to be invalid")
		}
	})

	t.Run("forced schema differs from the version", func(t *testing.T) {
		mismatch := func(r *Report) bool {
			for _, f := range r.Findings {
				if f.Severity == SeverityWarning && f.Path == fieldVersion && f.Rule == "MSF 5.1.1" {
					return true
				}
			}
			return false
		}
		for _, tc := range []struct {
			name, doc, force string
			want             bool
		}{
			{"other version", `{"version":"draft-01","tracks":[]}`, draft02, true},
			{"same version", `{"version":"draft-02","tracks":[]}`, draft02, false},
			{"not forced", `{"version":"draft-01","tracks":[]}`, "", false},
			{"delta update", `{"deltaUpdate":[{"op":"remove","tracks":[{"name":"x"}]}]}`, "draft-01", false},
		} {
			r, _ := e.Validate([]byte(tc.doc), tc.force)
			if !r.Valid {
				t.Errorf("%s: expected compliant; got:\n%s", tc.name, r.Text())
			}
			if got := mismatch(r); got != tc.want {
				t.Errorf("%s: mismatch warning = %v, want %v; got:\n%s", tc.name, got, tc.want, r.Text())
			}
		}
	})

	t.Run("unknown version is an error", func(t *testing.T) {
		r, _ := e.Validate([]byte(`{"version":"draft-99","tracks":[]}`), "")
		if r.Valid {
			t.Errorf("expected unknown version to be invalid")
		}
		if !errorRules(r)["MSF 5.1.1"] {
			t.Errorf("expected MSF 5.1.1 error for unknown version; got:\n%s", r.Text())
		}
	})

	t.Run("missing version is an error", func(t *testing.T) {
		r, _ := e.Validate([]byte(`{"tracks":[]}`), "")
		if r.Valid {
			t.Errorf("expected missing version to be invalid")
		}
	})
}

func TestInvalidJSON(t *testing.T) {
	e := newEngine(t)
	r, err := e.Validate([]byte(`{not json`), "")
	if err == nil {
		t.Errorf("expected an error for malformed JSON")
	}
	if r.Valid {
		t.Errorf("malformed JSON must not be reported valid")
	}
}
