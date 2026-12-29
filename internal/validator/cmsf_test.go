package validator

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const (
	cmsf02Examples = "../../testdata/cmsf-02-examples"
	draft01        = "draft-01"
)

// findingKeys returns the findings of a report as "severity path rule" lines,
// in report order.
func findingKeys(r *Report) []string {
	keys := []string{}
	for _, f := range r.Findings {
		keys = append(keys, string(f.Severity)+" "+f.Path+" "+f.Rule)
	}
	return keys
}

// editExample validates a CMSF draft-02 example after applying edit to it.
func editExample(t *testing.T, e *Engine, name string, edit func(cat map[string]any)) *Report {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(cmsf02Examples, name))
	if err != nil {
		t.Fatal(err)
	}
	var cat map[string]any
	if err := json.Unmarshal(data, &cat); err != nil {
		t.Fatal(err)
	}
	edit(cat)
	data, err = json.Marshal(cat)
	if err != nil {
		t.Fatal(err)
	}
	r, _ := e.Validate(data, "")
	return r
}

func trackOf(cat map[string]any, i int) map[string]any {
	return cat["tracks"].([]any)[i].(map[string]any)
}

func TestCMSF02Examples(t *testing.T) {
	// Every catalog example of draft-ietf-moq-cmsf-02 Section 6 must validate
	// without findings.
	e := newEngine(t)
	files, _ := filepath.Glob(filepath.Join(cmsf02Examples, "*.json"))
	if len(files) != 6 {
		t.Fatalf("found %d examples, want 6", len(files))
	}
	for _, f := range files {
		t.Run(filepath.Base(f), func(t *testing.T) {
			r := validateFile(t, e, f)
			if r.SchemaVersion != draft02 {
				t.Errorf("validated against %q, want %s", r.SchemaVersion, draft02)
			}
			if len(r.Findings) > 0 {
				t.Errorf("expected no findings; got:\n%s", r.Text())
			}
		})
	}
}

// TestCMSF02InvalidFixtures checks the exact findings of each fixture, so that
// a rule neither misses a violation nor flags the compliant tracks beside it.
func TestCMSF02InvalidFixtures(t *testing.T) {
	cases := map[string][]string{
		"required_fields": {
			"error tracks[0].framerate MSF 5.2.21", // video
			"error tracks[4].framerate MSF 5.2.21", // signlanguage
			"error tracks[5].lang MSF 5.2.33",      // audiodescription
		},
		"init_data": {
			"error tracks[2].initRef CMSF 3.1", // object-property
			"error tracks[3].initRef CMSF 3.1", // AUDIO_CONFIG on a video track
			"error tracks[4].initRef CMSF 3.1", // track-property on a subtitle track
		},
		"stream_mapping": {
			"error tracks[2] CMSF 3.5",                   // differs within the altGroup
			"error tracks[3].packagingMetadata CMSF 3.5", // unknown value
		},
		"emsg": {
			"error tracks[1].emsg CMSF 3.7.5.1",                // empty
			"error tracks[2].emsg CMSF 3.7.5.1",                // on a loc track
			"error tracks[3].emsg[0].schemeIdUri CMSF 3.7.5.1", // missing
			"error tracks[4].emsg[1] CMSF 3.7.5.1",             // duplicate
			"error tracks[5].emsg[1] CMSF 3.7.5.1",             // value after no value
			"error tracks[6].emsg[1] CMSF 3.7.5.1",             // no value after value
		},
		"sap_timeline": {
			"error tracks[2].depends CMSF 3.8.2", // absent
			"error tracks[3].depends CMSF 3.8.2", // two tracks
			"error tracks[4].depends CMSF 3.8.2", // a renderGroup
		},
		"content_protection": {
			"error contentProtections[3].refID CMSF 5.2.1.1", // duplicate
			"error tracks[0].encryptionScheme CMSF 5.1",      // cbcs
		},
	}
	files, _ := filepath.Glob("../../testdata/invalid/draft02_cmsf_*.json")
	if len(files) != len(cases) {
		t.Errorf("found %d draft02_cmsf fixtures, want %d", len(files), len(cases))
	}
	e := newEngine(t)
	for name, want := range cases {
		t.Run(name, func(t *testing.T) {
			r := validateFile(t, e, "../../testdata/invalid/draft02_cmsf_"+name+".json")
			got := findingKeys(r)
			slices.Sort(got)
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Errorf("findings:\n%s\nwant:\n%s\n%s",
					strings.Join(got, "\n"), strings.Join(want, "\n"), r.Text())
			}
		})
	}
}

func TestEmptyEmsgMessage(t *testing.T) {
	r := validateFile(t, newEngine(t), "../../testdata/invalid/draft02_cmsf_emsg.json")
	f, _ := findingFor(r, "tracks[1].emsg")
	if want := "invalid value []: emsg MUST contain at least one entry when present"; f.Message != want {
		t.Errorf("message = %q, want %q", f.Message, want)
	}
}

// TestSchemeConsistency checks that different protection schemes within an
// alternate group give a warning, not an error: the group may hold several
// switching sets.
func TestSchemeConsistency(t *testing.T) {
	e := newEngine(t)
	addCencTrack := func(altGroup float64) func(cat map[string]any) {
		return func(cat map[string]any) {
			cps := cat["contentProtections"].([]any)
			cp := map[string]any{}
			for k, v := range cps[0].(map[string]any) {
				cp[k] = v
			}
			cp["refID"], cp["scheme"] = "widevine-cenc", "cenc"
			cat["contentProtections"] = append(cps, cp)

			track := map[string]any{}
			for k, v := range trackOf(cat, 0) {
				track[k] = v
			}
			track["name"], track["altGroup"] = "video_cenc", altGroup
			track["contentProtectionRefIDs"] = []any{"widevine-cenc"}
			cat["tracks"] = append(cat["tracks"].([]any), track)
		}
	}

	r := editExample(t, e, "6.4.json", addCencTrack(1))
	if got, want := findingKeys(r), []string{"warning tracks[2] CMSF 5.2.1.3"}; !r.Valid || !slices.Equal(got, want) {
		t.Errorf("same altGroup: findings %v, want %v", got, want)
	}
	r = editExample(t, e, "6.4.json", addCencTrack(2))
	if len(r.Findings) > 0 {
		t.Errorf("separate altGroups: expected no findings; got:\n%s", r.Text())
	}
}

// TestCMSFRulesAndLOCMAF checks that the rules for cmaf tracks are not applied
// to locmaf tracks, except that emsg is allowed on cmaf tracks only.
func TestCMSFRulesAndLOCMAF(t *testing.T) {
	e := newEngine(t)
	toLOCMAF := func(cat map[string]any) map[string]any {
		track := trackOf(cat, 0)
		track["packaging"], track["packagingMetadata"] = "locmaf", "version=0.4"
		return track
	}

	r := editExample(t, e, "6.4.json", func(cat map[string]any) {
		delete(toLOCMAF(cat), "framerate")
		cat["initDataList"].([]any)[0].(map[string]any)["type"] = "object-property"
	})
	if len(r.Findings) > 0 {
		t.Errorf("expected no findings; got:\n%s", r.Text())
	}

	r = editExample(t, e, "6.6.json", func(cat map[string]any) { toLOCMAF(cat) })
	if got, want := findingKeys(r), []string{"error tracks[0].emsg CMSF 3.7.5.1"}; !slices.Equal(got, want) {
		t.Errorf("emsg: findings %v, want %v", got, want)
	}
}

// TestCMSF02RulesNotInDraft01 checks that the rules new in CMSF draft-02 do not
// make a draft-01 catalog non-compliant.
func TestCMSF02RulesNotInDraft01(t *testing.T) {
	e := newEngine(t)
	files, _ := filepath.Glob("../../testdata/invalid/draft02_cmsf_*.json")
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		r, _ := e.Validate([]byte(strings.Replace(string(data), draft02, draft01, 1)), "")
		for _, fi := range r.Findings {
			if fi.Severity == SeverityError && strings.HasPrefix(fi.Rule, "CMSF") {
				t.Errorf("%s as draft-01: unexpected error %s at %s (%s)", filepath.Base(f), fi.Message, fi.Path, fi.Rule)
			}
		}
	}
}

// TestCMSFRulesInDelta checks that the per-track rules cover the tracks added
// by a delta update.
func TestCMSFRulesInDelta(t *testing.T) {
	doc := `{"generatedAt":1,"deltaUpdate":[{"op":"add","tracks":[
		{"name":"sap","packaging":"eventtimeline","isLive":true,"eventType":"org.ietf.moq.cmsf.sap"},
		{"name":"a","packaging":"loc","isLive":true,"emsg":[{"schemeIdUri":"urn:x"}]}]}]}`
	r, _ := newEngine(t).Validate([]byte(doc), draft02)
	want := []string{
		"error deltaUpdate[0].tracks[0].depends CMSF 3.8.2",
		"error deltaUpdate[0].tracks[1].emsg CMSF 3.7.5.1",
	}
	if got := findingKeys(r); !slices.Equal(got, want) {
		t.Errorf("findings %v, want %v", got, want)
	}
}
