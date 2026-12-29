package validator

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// The rules in this file come from draft-ietf-moq-cmsf-02 and apply from
// draft-02 on. Those for a "cmaf" track are not applied to a "locmaf" track,
// whose requirements [LOCMAF] Section 5 defines on its own.

const (
	packagingCMAF    = "cmaf"
	keyStreamMapping = "streamMapping" // packagingMetadata key
	eventTypeSAP     = "org.ietf.moq.cmsf.sap"
)

// cencSchemes are the protection schemes of Common Encryption.
var cencSchemes = []string{"cenc", "cbc1", "cens", "cbcs"}

// configProperties maps a track role to the property type that carries its
// CMAF header (MSF Section 12.2). Other roles have none.
var configProperties = map[string]struct {
	name string
	id   uint64
}{
	"video": {"VIDEO_CONFIG", 0x0D},
	"audio": {"AUDIO_CONFIG", 0x0F},
}

// checkCMSFTrack applies the CMSF rules that concern a single track.
func checkCMSFTrack(report *Report, track map[string]any, path string, p *profile) {
	checkEmsg(report, track, path, p)
	checkSAPTimeline(report, track, path)

	if track[fieldPackaging] == packagingCMAF {
		es, _ := track[fieldEncryptionScheme].(string)
		if slices.Contains(cencSchemes, strings.ToLower(es)) {
			report.addError(path+"."+fieldEncryptionScheme, ruleCMAFEncryption,
				"encryptionScheme MUST NOT be used to signal Common Encryption (%q) on a cmaf track; "+
					"use contentProtectionRefIDs", es)
		}
	}
}

// checkEmsg enforces that emsg appears only on cmaf tracks and that no two of
// its entries overlap: same schemeIdUri and value, or same schemeIdUri where
// one entry has no value and thus covers all of them.
func checkEmsg(report *Report, track map[string]any, path string, p *profile) {
	emsg, ok := track[fieldEmsg]
	if !ok {
		return
	}
	rule := p.rules[fieldEmsg]
	path += "." + fieldEmsg
	if pkg, _ := track[fieldPackaging].(string); pkg != packagingCMAF {
		report.addError(path, rule,
			"emsg MUST NOT be present unless packaging is \"cmaf\" (packaging is %q)", pkg)
		return
	}
	list, _ := emsg.([]any)
	seen := map[string][]any{} // schemeIdUri -> values so far, nil when absent
	for i, e := range list {
		entry, ok := e.(map[string]any)
		if !ok {
			continue
		}
		uri, ok := entry["schemeIdUri"].(string)
		if !ok {
			continue // reported by CUE
		}
		value := entry["value"]
		switch {
		case slices.Contains(seen[uri], value):
			report.addError(fmt.Sprintf("%s[%d]", path, i), rule,
				"duplicate emsg entry: schemeIdUri %q with the same value is already listed", uri)
		case len(seen[uri]) > 0 && (value == nil || slices.Contains(seen[uri], nil)):
			report.addError(fmt.Sprintf("%s[%d]", path, i), rule,
				"an emsg entry without a value covers every value of its scheme and "+
					"MUST NOT be combined with another entry for schemeIdUri %q", uri)
		}
		seen[uri] = append(seen[uri], value)
	}
}

// checkSAPTimeline enforces that a SAP Type timeline track names the one media
// track it describes. That the name resolves is checked by checkDepends.
func checkSAPTimeline(report *Report, track map[string]any, path string) {
	if track[fieldEventType] != eventTypeSAP {
		return
	}
	deps, _ := track[fieldDepends].([]any)
	if len(deps) == 1 {
		if _, ok := deps[0].(string); ok {
			return
		}
	}
	report.addError(path+"."+fieldDepends, ruleSAPTimeline,
		"a SAP Type timeline track MUST carry depends with exactly one String, the name of the media track it describes")
}

// checkCMSFCatalog applies the CMSF rules that span tracks or refer to other
// parts of the catalog.
func checkCMSFCatalog(report *Report, raw map[string]any, entries []trackEntry, p *profile) {
	checkCMAFInitData(report, raw, entries)
	checkStreamMappingConsistency(report, entries)
	checkSchemeConsistency(report, checkRefIDs(report, raw, p), entries, p)
}

// checkCMAFInitData enforces which initDataList types a cmaf track may
// reference: inline for any role, and track-property with VIDEO_CONFIG for a
// video track or AUDIO_CONFIG for an audio track.
func checkCMAFInitData(report *Report, raw map[string]any, entries []trackEntry) {
	initData := map[string]map[string]any{}
	list, _ := raw[fieldInitDataList].([]any)
	for _, e := range list {
		if entry, ok := e.(map[string]any); ok {
			if id, ok := entry["id"].(string); ok {
				initData[id] = entry
			}
		}
	}
	for _, e := range entries {
		if e.track[fieldPackaging] != packagingCMAF {
			continue
		}
		ref, _ := e.track[fieldInitRef].(string)
		entry, ok := initData[ref]
		if !ok {
			continue // a missing or dangling initRef is reported by CUE
		}
		path := e.path + "." + fieldInitRef
		switch entry["type"] {
		case "object-property":
			report.addError(path, ruleCMAFInitData,
				"a cmaf track MUST NOT use init data of type \"object-property\" (entry %q)", ref)
		case "track-property":
			role, _ := e.track[fieldRole].(string)
			prop, ok := configProperties[role]
			if !ok {
				report.addError(path, ruleCMAFInitData,
					"init data of type \"track-property\" is only defined for the roles \"video\" and \"audio\"; "+
						"a cmaf track with another role MUST use \"inline\" (role is %q)", role)
				continue
			}
			data, _ := entry[fieldInitData].(string)
			id, err := strconv.ParseUint(strings.TrimPrefix(strings.ToLower(data), "0x"), 16, 64)
			if err == nil && id != prop.id { // malformed hex is reported by CUE
				report.addError(path, ruleCMAFInitData,
					"the CMAF header of a cmaf track with role %q is carried in %s, so the data of entry %q MUST be \"0x%02X\" (it is %q)",
					role, prop.name, ref, prop.id, data)
			}
		}
	}
}

// checkStreamMappingConsistency enforces that the cmaf tracks of an alternate
// group use the same streamMapping, "group" being the default.
func checkStreamMappingConsistency(report *Report, entries []trackEntry) {
	for _, g := range groupTracks(entries, fieldAltGroup) {
		var first trackEntry
		var want string
		for _, e := range g.tracks {
			if e.track[fieldPackaging] != packagingCMAF {
				continue
			}
			md, _ := e.track[fieldPackagingMetadata].(string)
			got, ok := metadataValue(parsePackagingMetadata(md), keyStreamMapping)
			if !ok {
				got = "group"
			}
			if !slices.Contains(streamMappings, got) {
				continue // reported by checkPackagingMetadata
			}
			if want == "" {
				first, want = e, got
				continue
			}
			if got != want {
				report.addError(e.path, ruleCMAFStreamMapping,
					"cmaf tracks in altGroup %v MUST use the same streamMapping: %s uses %q, %s uses %q",
					g.id, first.path, want, e.path, got)
				break // one finding per group
			}
		}
	}
}

// checkRefIDs reports duplicate refIDs in contentProtections and returns the
// protection scheme of each refID.
func checkRefIDs(report *Report, raw map[string]any, p *profile) map[string]string {
	schemes := map[string]string{}
	list, _ := raw[fieldContentProtections].([]any)
	for i, e := range list {
		entry, ok := e.(map[string]any)
		if !ok {
			continue
		}
		refID, ok := entry[fieldRefID].(string)
		if !ok {
			continue
		}
		if _, dup := schemes[refID]; dup {
			report.addError(fmt.Sprintf("%s[%d].%s", fieldContentProtections, i, fieldRefID), p.rules[fieldRefID],
				"duplicate contentProtections refID %q; a refID is a unique identifier within the catalog", refID)
			continue
		}
		schemes[refID], _ = entry[fieldScheme].(string)
	}
	return schemes
}

// checkSchemeConsistency warns when the protected cmaf tracks of an alternate
// group use different protection schemes. All tracks of a switching set MUST
// use the same one, but an alternate group may hold several switching sets,
// which the catalog does not tell apart, so this is not an error.
func checkSchemeConsistency(report *Report, schemes map[string]string, entries []trackEntry, p *profile) {
	for _, g := range groupTracks(entries, fieldAltGroup) {
		var first trackEntry
		var want string
		for _, e := range g.tracks {
			if e.track[fieldPackaging] != packagingCMAF {
				continue
			}
			got := trackSchemes(e.track, schemes)
			if got == "" {
				continue
			}
			if want == "" {
				first, want = e, got
				continue
			}
			if got != want {
				report.addWarning(e.path, p.rules[fieldScheme],
					"cmaf tracks in altGroup %v use different protection schemes (%s: %s, %s: %s); "+
						"all tracks of a switching set MUST use the same scheme",
					g.id, first.path, want, e.path, got)
				break // one finding per group
			}
		}
	}
}

// trackSchemes returns the sorted, comma-separated protection schemes that the
// contentProtectionRefIDs of a track refer to, or "" when there are none.
func trackSchemes(track map[string]any, schemes map[string]string) string {
	refs, _ := track[fieldCPRefs].([]any)
	var out []string
	for _, r := range refs {
		ref, _ := r.(string)
		if s := schemes[ref]; s != "" {
			out = append(out, s)
		}
	}
	slices.Sort(out)
	return strings.Join(slices.Compact(out), ",")
}
