package validator

import (
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"
)

// trackEntry is a declared track together with where it was found.
type trackEntry struct {
	path  string // e.g. "tracks[2]"
	list  string // "tracks" or "publishTracks"
	track map[string]any
}

// runSemanticChecks applies the cross-field and cross-reference rules that the
// CUE schema does not cover. The profile selects the rules of the catalog's
// schema version.
func runSemanticChecks(report *Report, raw map[string]any, isDelta bool, p *profile) {
	checkUnknownFields(report, raw, "", p.rootFields, p.rootLower, nil, p)

	if isDelta {
		// Delta updates are validated structurally by CUE; add the "MUST NOT"
		// field rules and the per-track rules for added tracks here.
		checkDeltaRootFields(report, raw, p)
		checkDeltaTracks(report, raw, p)
		return
	}

	checkInitDataDuplicates(report, raw, p)
	checkDRMSystems(report, raw, p)

	// Note: resolution of initRef -> initDataList.id and
	// contentProtectionRefIDs -> contentProtections.refID is enforced by the
	// CUE schema (#refCheck), not here.

	var entries []trackEntry
	anyLiveTrack := false
	for _, field := range []string{fieldTracks, fieldPublishTracks} {
		tracks, ok := raw[field].([]any)
		if !ok {
			continue
		}
		for i, t := range tracks {
			track, ok := t.(map[string]any)
			if !ok {
				continue
			}
			path := fmt.Sprintf("%s[%d]", field, i)
			if live, ok := track[fieldIsLive].(bool); ok && live {
				anyLiveTrack = true
			}
			checkTrack(report, track, path, p)
			if p.rev >= 2 {
				checkParentFieldsAbsent(report, track, path, p)
				checkPublishOnlyTrack(report, track, path, field)
			}
			entries = append(entries, trackEntry{path: path, list: field, track: track})
		}
	}

	checkUniqueNames(report, entries, p)
	if p.rev >= 2 {
		checkDepends(report, entries, p)
		checkGroupConsistency(report, entries, p)
		checkCMSFCatalog(report, raw, entries, p)
	}
	if p.rev == 1 {
		checkGeneratedAt(report, raw, anyLiveTrack, p)
	}
}

// checkDeltaRootFields reports the root fields a delta update MUST NOT carry
// (Section 5.3). Draft-01 forbids version and tracks; from draft-02 on, every
// root field other than deltaUpdate and generatedAt is forbidden.
func checkDeltaRootFields(report *Report, raw map[string]any, p *profile) {
	rule := p.rules[fieldDeltaUpdate]
	if p.rev == 1 {
		if _, ok := raw[fieldVersion]; ok {
			report.addError(fieldVersion, rule, "a delta update MUST NOT contain a version field")
		}
		if _, ok := raw[fieldTracks]; ok {
			report.addError(fieldTracks, rule, "a delta update MUST NOT contain a tracks field; use deltaUpdate operations")
		}
		return
	}
	for key := range raw {
		if !p.rootFields[key] || key == fieldDeltaUpdate || key == fieldGeneratedAt {
			continue
		}
		report.addError(key, rule,
			"a delta update MUST NOT contain the root field %q; only deltaUpdate and generatedAt are allowed", key)
	}
}

// checkDeltaTracks applies the per-track rules to the tracks of the delta
// operations: in draft-01 the eventType placement rule for added tracks, from
// draft-02 on the full track checks for added tracks.
func checkDeltaTracks(report *Report, raw map[string]any, p *profile) {
	ops, ok := raw[fieldDeltaUpdate].([]any)
	if !ok {
		return
	}
	for i, o := range ops {
		op, ok := o.(map[string]any)
		if !ok || op["op"] != "add" {
			continue
		}
		tracks, ok := op["tracks"].([]any)
		if !ok {
			continue
		}
		for j, t := range tracks {
			track, ok := t.(map[string]any)
			if !ok {
				continue
			}
			path := fmt.Sprintf("deltaUpdate[%d].tracks[%d]", i, j)
			if p.rev == 1 {
				checkEventType(report, track, path, p)
				continue
			}
			checkTrack(report, track, path, p)
			checkParentFieldsAbsent(report, track, path, p)
		}
	}
}

// checkEventType enforces that eventType appears only on eventtimeline tracks.
// The required-when-eventtimeline half is handled by CUE.
func checkEventType(report *Report, track map[string]any, path string, p *profile) {
	if _, ok := track[fieldEventType]; !ok {
		return
	}
	if pkg, _ := track[fieldPackaging].(string); pkg != "eventtimeline" {
		report.addError(path+".eventType", p.rules[fieldEventType],
			"eventType MUST NOT be present unless packaging is \"eventtimeline\" (packaging is %q)", pkg)
	}
}

// checkTrack runs the per-track semantic rules. Reference resolution (initRef,
// contentProtectionRefIDs) is handled by the CUE schema, not here.
func checkTrack(report *Report, track map[string]any, path string, p *profile) {
	checkUnknownFields(report, track, path, p.trackFields, p.trackLower, p.removedTrackFields, p)
	checkEventType(report, track, path, p)

	_, hasTargetLatency := track[fieldTargetLatency]
	_, hasBuffers := track[fieldBuffers]
	if hasTargetLatency && hasBuffers {
		report.addError(path, p.rules[fieldTargetLatency],
			"targetLatency and buffers are mutually exclusive; a track MUST NOT carry both")
	}

	if dur, ok := track[fieldTrackDuration]; ok {
		if live, ok := track[fieldIsLive].(bool); ok && live {
			report.addError(path+".trackDuration", p.rules[fieldTrackDuration],
				"trackDuration MUST NOT be present when isLive is true (value: %v)", dur)
		}
	}

	checkPackagingMetadata(report, track, path, p)
	if p.rev >= 2 {
		checkCMSFTrack(report, track, path, p)
	}

	// SHOULD-level recommendations.
	if role, _ := track[fieldRole].(string); role == "video" {
		if _, ok := track[fieldWidth]; !ok {
			report.addWarning(path, p.rules[fieldWidth], "video track SHOULD declare width")
		}
		if _, ok := track[fieldHeight]; !ok {
			report.addWarning(path, p.rules[fieldHeight], "video track SHOULD declare height")
		}
	}
}

// metadataPair is one key=value pair of packagingMetadata.
type metadataPair struct{ key, value string }

// parsePackagingMetadata splits a packagingMetadata value into its key=value
// pairs, in order. Malformed pairs are skipped; their syntax is checked by CUE.
func parsePackagingMetadata(s string) []metadataPair {
	var pairs []metadataPair
	for part := range strings.SplitSeq(s, ";") {
		if k, v, ok := strings.Cut(part, "="); ok {
			pairs = append(pairs, metadataPair{k, v})
		}
	}
	return pairs
}

// metadataValue returns the first value of key; later duplicates are ignored
// (MSF draft-02 Section 5.2.5).
func metadataValue(pairs []metadataPair, key string) (string, bool) {
	for _, kv := range pairs {
		if kv.key == key {
			return kv.value, true
		}
	}
	return "", false
}

// locmafVersionRE is the "x.y" form of a LOCMAF packaging version.
var locmafVersionRE = regexp.MustCompile(`^[0-9]+\.[0-9]+$`)

// streamMappings are the stream-mapping modes of loc (MSF draft-02 Section
// 4.1.1) and cmaf (CMSF draft-02 Section 3.5) tracks.
var streamMappings = []string{"group", "object"}

// checkPackagingMetadata checks the keys of packagingMetadata that are defined
// for the track's packaging: streamMapping for loc and cmaf (from draft-02 on)
// and the LOCMAF version for locmaf.
func checkPackagingMetadata(report *Report, track map[string]any, path string, p *profile) {
	pkg, _ := track[fieldPackaging].(string)
	md, hasMD := track[fieldPackagingMetadata].(string)
	pairs := parsePackagingMetadata(md)
	mdPath := path + ".packagingMetadata"

	if hasMD && p.rev >= 2 {
		seen := map[string]bool{}
		for _, kv := range pairs {
			if seen[kv.key] {
				report.addWarning(mdPath, p.rules[fieldPackagingMetadata],
					"packagingMetadata repeats the key %q; only the first occurrence is used", kv.key)
			}
			seen[kv.key] = true
		}
	}

	switch pkg {
	case "loc", packagingCMAF:
		if p.rev < 2 {
			return
		}
		rule := p.rules[fieldPackagingMetadata]
		if pkg == packagingCMAF {
			rule = ruleCMAFStreamMapping
		}
		if v, ok := metadataValue(pairs, keyStreamMapping); ok && !slices.Contains(streamMappings, v) {
			report.addError(mdPath, rule,
				"streamMapping %q is not a stream-mapping mode of a %s track; allowed values: \"group\", \"object\"", v, pkg)
		}
	case "locmaf":
		checkLocmafVersion(report, track, path, pairs, hasMD, p)
	}
}

// checkLocmafVersion enforces that a locmaf track signals its LOCMAF packaging
// version ([LOCMAF] Section 5). From LOCMAF 0.4 the version is the version key
// of packagingMetadata. A draft-01 catalog may instead carry the locmafVersion
// field that LOCMAF used up to 0.3 (its x.y form is checked by CUE).
func checkLocmafVersion(report *Report, track map[string]any, path string,
	pairs []metadataPair, hasMD bool, p *profile) {
	mdPath := path + ".packagingMetadata"
	if !hasMD {
		if p.rev >= 2 {
			return // the missing packagingMetadata is reported by CUE
		}
		if _, ok := track[fieldLocmafVersion]; !ok {
			report.addError(mdPath, ruleLOCMAF,
				"a locmaf track MUST signal its LOCMAF packaging version, as packagingMetadata "+
					"\"version=x.y\" (LOCMAF 0.4 and later) or locmafVersion (up to LOCMAF 0.3)")
		}
		return
	}
	v, ok := metadataValue(pairs, "version")
	switch {
	case !ok:
		report.addError(mdPath, ruleLOCMAF,
			"packagingMetadata of a locmaf track MUST carry a version key with the LOCMAF packaging version (e.g. \"version=0.4\")")
	case !locmafVersionRE.MatchString(v):
		report.addError(mdPath, ruleLOCMAF,
			"LOCMAF packaging version %q is not of the form x.y (e.g. \"0.4\")", v)
	}
}

// checkParentFieldsAbsent reports parentName/parentNamespace outside a clone
// or update operation (MSF draft-02 Sections 5.2.34, 5.2.35).
func checkParentFieldsAbsent(report *Report, track map[string]any, path string, p *profile) {
	for _, f := range []string{fieldParentName, fieldParentNamespace} {
		if _, ok := track[f]; ok {
			report.addError(path+"."+f, p.rules[f],
				"%s MUST only be included inside a clone or update operation of a delta update", f)
		}
	}
}

// checkPublishOnlyTrack enforces the catalog requirements of log and metrics
// tracks (MSF draft-02 Sections 9.4, 10.4): they are declared in
// publishTracks, with the matching role.
func checkPublishOnlyTrack(report *Report, track map[string]any, path, list string) {
	pkg, _ := track[fieldPackaging].(string)
	var rule, role string
	switch pkg {
	case "moqlog":
		rule, role = "MSF 9.4", "log"
	case "moqmetrics":
		rule, role = "MSF 10.4", "metrics"
	default:
		return
	}
	if list != fieldPublishTracks {
		report.addError(path, rule, "a %q track MUST be declared in publishTracks, not in %s", pkg, list)
	}
	if got, _ := track[fieldRole].(string); got != role {
		report.addError(path+".role", rule, "a %q track MUST carry role %q (role is %q)", pkg, role, got)
	}
}

// checkUniqueNames enforces that track names are unique per namespace. In
// draft-01 each track list is checked on its own; from draft-02 on the Full
// Track Name is unique within the whole catalog (Section 5.2.3).
func checkUniqueNames(report *Report, entries []trackEntry, p *profile) {
	seen := map[string]string{} // key -> path of first occurrence
	for _, e := range entries {
		name, ok := e.track[fieldName].(string)
		if !ok {
			continue // missing name is reported by CUE
		}
		ns, _ := e.track[fieldNamespace].(string) // empty means "inherits the catalog namespace"
		key := ns + "\x00" + name
		if p.rev == 1 {
			key = e.list + "\x00" + key
		}
		first, dup := seen[key]
		if !dup {
			seen[key] = e.path
			continue
		}
		nsLabel := ns
		if nsLabel == "" {
			nsLabel = "(inherited)"
		}
		report.addError(e.path+".name", p.rules[fieldName],
			"duplicate track name %q in namespace %s (first declared at %s); names MUST be unique per namespace",
			name, nsLabel, first)
	}
}

// checkDepends resolves the depends entries (MSF draft-02 Section 5.2.15): a
// String MUST match the name of exactly one other track, a Number MUST match a
// renderGroup declared in the catalog.
func checkDepends(report *Report, entries []trackEntry, p *profile) {
	nameCount := map[string]int{}
	renderGroups := map[float64]bool{}
	for _, e := range entries {
		if name, ok := e.track[fieldName].(string); ok {
			nameCount[name]++
		}
		if g, ok := e.track[fieldRenderGroup].(float64); ok {
			renderGroups[g] = true
		}
	}
	rule := p.rules[fieldDepends]
	for _, e := range entries {
		deps, ok := e.track[fieldDepends].([]any)
		if !ok {
			continue
		}
		own, _ := e.track[fieldName].(string)
		for j, d := range deps {
			depPath := fmt.Sprintf("%s.depends[%d]", e.path, j)
			switch v := d.(type) {
			case string:
				others := nameCount[v]
				if v == own {
					others--
				}
				switch {
				case others == 0:
					report.addError(depPath, rule, "depends entry %q does not resolve to any other track in the catalog", v)
				case others > 1:
					report.addError(depPath, rule,
						"depends entry %q is ambiguous: it MUST match exactly one other track, but %d tracks have that name", v, others)
				}
			case float64:
				if !renderGroups[v] {
					report.addError(depPath, rule, "depends entry %v does not resolve to any renderGroup in the catalog", v)
				}
			}
		}
	}
}

// groupRule is a field whose value MUST be identical across the tracks of a
// render or alternate group (MSF draft-02 Sections 5.2.9, 5.2.10, 5.2.45).
type groupRule struct {
	group string   // "renderGroup" or "altGroup"
	field []string // fields that must match within the group
}

var groupRules = []groupRule{
	{fieldRenderGroup, []string{fieldTargetLatency, fieldBuffers}},
	{fieldAltGroup, []string{fieldTargetLatency, fieldBuffers, fieldAccessibleWindowTime}},
}

// trackGroup is the tracks that share a renderGroup or altGroup number.
type trackGroup struct {
	id     float64
	tracks []trackEntry
}

// groupTracks groups the entries of the tracks array by the given group field,
// in order of appearance.
func groupTracks(entries []trackEntry, field string) []trackGroup {
	var groups []trackGroup
	index := map[float64]int{}
	for _, e := range entries {
		if e.list != fieldTracks {
			continue
		}
		id, ok := e.track[field].(float64)
		if !ok {
			continue
		}
		i, seen := index[id]
		if !seen {
			i = len(groups)
			index[id] = i
			groups = append(groups, trackGroup{id: id})
		}
		groups[i].tracks = append(groups[i].tracks, e)
	}
	return groups
}

// checkGroupConsistency reports tracks of the same render or alternate group
// whose targetLatency, buffers or accessibleWindowTime differ. An absent field
// differs from a present one. Only the tracks array is considered.
func checkGroupConsistency(report *Report, entries []trackEntry, p *profile) {
	for _, gr := range groupRules {
		for _, g := range groupTracks(entries, gr.group) {
			for _, field := range gr.field {
				first := g.tracks[0]
				for _, e := range g.tracks[1:] {
					if reflect.DeepEqual(first.track[field], e.track[field]) {
						continue
					}
					report.addError(e.path, p.rules[field],
						"tracks in %s %v MUST have identical %s: %s has %s, %s has %s",
						gr.group, g.id, field, first.path, describe(first.track[field]), e.path, describe(e.track[field]))
					break // one finding per group and field
				}
			}
		}
	}
}

// describe renders a JSON value for a message; an absent value reads "none".
func describe(v any) string {
	if v == nil {
		return "none"
	}
	return fmt.Sprintf("%v", v)
}

// checkGeneratedAt warns when generatedAt is present although nothing is live
// (draft-01 Section 5.1.2; the restriction was removed in draft-02).
func checkGeneratedAt(report *Report, raw map[string]any, anyLiveTrack bool, p *profile) {
	if _, ok := raw[fieldGeneratedAt]; !ok {
		return
	}
	if !anyLiveTrack {
		report.addWarning(fieldGeneratedAt, p.rules[fieldGeneratedAt],
			"generatedAt SHOULD NOT be present when no track is live")
	}
}

// checkUnknownFields warns about field names that are neither recognized nor
// namespaced custom fields. Recognized names misspelled by case are flagged
// with a "did you mean" hint, and fields this version removed say what
// replaced them.
func checkUnknownFields(report *Report, obj map[string]any, path string, known map[string]bool,
	knownLower map[string]string, removed map[string]removedField, p *profile) {
	for key := range obj {
		if known[key] {
			continue
		}
		fieldPath := key
		if path != "" {
			fieldPath = path + "." + key
		}
		if r, ok := removed[key]; ok {
			report.addWarning(fieldPath, r.rule, "%s", r.msg)
			continue
		}
		if canonical, ok := knownLower[strings.ToLower(key)]; ok {
			report.addWarning(fieldPath, p.rules[canonical],
				"unrecognized field %q; did you mean %q?", key, canonical)
			continue
		}
		if strings.Contains(key, ".") {
			// Reverse-DNS / vendor-namespaced custom field: allowed, ignored.
			continue
		}
		report.addWarning(fieldPath, ruleUnknownField,
			"unrecognized field %q; parsers will ignore it (custom fields SHOULD use reverse-DNS names to avoid collisions)", key)
	}
}

// checkDRMSystems reports unrecognized fields in the drmSystem object of each
// CMSF contentProtections entry, with a hint for a known wrong name such as
// "authURL" for "authzURL".
func checkDRMSystems(report *Report, raw map[string]any, p *profile) {
	list, ok := raw[fieldContentProtections].([]any)
	if !ok {
		return
	}
	for i, e := range list {
		entry, ok := e.(map[string]any)
		if !ok {
			continue
		}
		ds, ok := entry[fieldDRMSystem].(map[string]any)
		if !ok {
			continue
		}
		path := fmt.Sprintf("%s[%d].%s", fieldContentProtections, i, fieldDRMSystem)
		checkUnknownFields(report, ds, path, p.drmSystemFields, p.drmSystemLower, p.misnamedDRMFields, p)
	}
}

// checkInitDataDuplicates reports duplicate ids in initDataList, which MUST be
// unique within the catalog (Section 5.1.7). Resolution of references to these
// ids is handled by the CUE schema.
func checkInitDataDuplicates(report *Report, raw map[string]any, p *profile) {
	list, ok := raw[fieldInitDataList].([]any)
	if !ok {
		return
	}
	seen := map[string]int{}
	for i, e := range list {
		entry, ok := e.(map[string]any)
		if !ok {
			continue
		}
		id, ok := entry["id"].(string)
		if !ok {
			continue
		}
		seen[id]++
		if seen[id] == 2 {
			report.addError(fmt.Sprintf("initDataList[%d].id", i), p.rules[fieldInitDataList],
				"duplicate initDataList id %q; ids MUST be unique within the catalog", id)
		}
	}
}
