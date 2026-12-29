package validator

import (
	"strings"
)

// profile holds the version-specific parts of the Go layer: the specification
// references attached to findings, the recognized field names, and which
// semantic rules apply. Each embedded schema version has one.
type profile struct {
	// rev is the MSF draft revision (1 for draft-01, 2 for draft-02, ...).
	// Rules introduced by a revision apply from that revision on.
	rev int
	// rules maps a field name to its specification reference.
	rules map[string]string
	// rootFields and trackFields are the recognized field names.
	rootFields  map[string]bool
	trackFields map[string]bool
	// removedTrackFields maps a track field that this version no longer
	// defines to the warning that explains what replaced it.
	removedTrackFields map[string]removedField
	// drmSystemFields are the recognized fields of a CMSF drmSystem object,
	// and misnamedDRMFields maps known wrong names to a warning.
	drmSystemFields   map[string]bool
	misnamedDRMFields map[string]removedField

	rootLower      map[string]string
	trackLower     map[string]string
	drmSystemLower map[string]string
}

// removedField describes a field that a later version dropped or replaced.
type removedField struct {
	rule, msg string
}

// ref returns the spec reference for the leaf field of a dotted path, e.g.
// "tracks[0].samplerate" -> "MSF 5.2.29". A leaf without a reference of its
// own takes that of the nearest enclosing field, e.g.
// "contentProtections[0].drmSystem.authzURL.url" -> the authzURL section.
func (p *profile) ref(path string) string {
	for {
		if r := p.rules[leafField(path)]; r != "" {
			return r
		}
		i := strings.LastIndexByte(path, '.')
		if i < 0 {
			return ""
		}
		path = path[:i]
	}
}

// leafField returns the trailing field name of a dotted path, stripping any
// trailing index, e.g. "tracks[0].contentProtectionRefIDs[1]" -> "contentProtectionRefIDs".
func leafField(path string) string {
	leaf := path
	if i := strings.LastIndexByte(leaf, '.'); i >= 0 {
		leaf = leaf[i+1:]
	}
	if i := strings.IndexByte(leaf, '['); i >= 0 {
		leaf = leaf[:i]
	}
	return leaf
}

// lowerOf maps a lower-cased recognized name to its canonical spelling, used to
// detect case typos such as "sampleRate" for "samplerate".
func lowerOf(known map[string]bool) map[string]string {
	m := make(map[string]string, len(known))
	for k := range known {
		m[strings.ToLower(k)] = k
	}
	return m
}

// Recurring rule references.
const (
	ruleUnknownField = "MSF 5"
	ruleInitData     = "MSF 5.1.7"
	ruleLOCMAF       = "LOCMAF 5"
	ruleAuthInfo02   = "MSF 5.2.42" // authInfo in draft-02, which replaces token

	// CMSF draft-02 rules that no single catalog field stands for.
	ruleCMAFInitData      = "CMSF 3.1"
	ruleCMAFStreamMapping = "CMSF 3.5"
	ruleSAPTimeline       = "CMSF 3.8.2"
	ruleCMAFEncryption    = "CMSF 5.1"
)

// Field locations, used to derive the recognized field sets from a rules table.
const (
	inRoot      = iota // a root catalog field
	inTrack            // a track field
	inDeltaOp          // a field of a deltaUpdate operation
	inInitData         // a field of an initDataList entry
	inCMSFDRM          // a field of a contentProtections entry
	inDRMSystem        // a field of the drmSystem object of a contentProtections entry
)

// fieldRef is one row of a rules table: a field, where it lives and the
// section that defines it.
type fieldRef struct {
	name string
	loc  int
	rule string
}

// newProfile builds a profile from a rules table.
func newProfile(rev int, table []fieldRef, removed map[string]removedField) *profile {
	p := &profile{
		rev:                rev,
		rules:              map[string]string{},
		rootFields:         map[string]bool{},
		trackFields:        map[string]bool{},
		removedTrackFields: removed,
		drmSystemFields:    map[string]bool{},
	}
	for _, f := range table {
		p.rules[f.name] = f.rule
		switch f.loc {
		case inRoot:
			p.rootFields[f.name] = true
		case inTrack:
			p.trackFields[f.name] = true
		case inDRMSystem:
			p.drmSystemFields[f.name] = true
		}
	}
	p.rootLower = lowerOf(p.rootFields)
	p.trackLower = lowerOf(p.trackFields)
	p.drmSystemLower = lowerOf(p.drmSystemFields)
	p.misnamedDRMFields = map[string]removedField{
		"authURL": {p.rules[fieldAuthzURL],
			`unrecognized field "authURL"; the Authorization URL is "authzURL", as in DASH-IF's Authzurl`},
	}
	return p
}

// profiles maps a schema version to its profile.
var profiles = map[string]*profile{
	"draft-01": draft01Profile(),
	"draft-02": draft02Profile(),
}

// draft01Profile covers draft-ietf-moq-msf-01 and draft-ietf-moq-cmsf-01.
func draft01Profile() *profile {
	return newProfile(1, []fieldRef{
		// Root catalog fields (Section 5.1).
		{fieldVersion, inRoot, "MSF 5.1.1"},
		{fieldGeneratedAt, inRoot, "MSF 5.1.2"},
		{"isComplete", inRoot, "MSF 5.1.3"},
		{fieldTracks, inRoot, "MSF 5.1.4"},
		{fieldPublishTracks, inRoot, "MSF 5.1.5"},
		{fieldDeltaUpdate, inRoot, "MSF 5.3"},
		{fieldInitDataList, inRoot, ruleInitData},
		{fieldContentProtections, inRoot, "CMSF 4.1.1"},
		{"op", inDeltaOp, "MSF 5.1.6"},
		// Track fields (Section 5.2).
		{fieldNamespace, inTrack, "MSF 5.2.2"},
		{fieldName, inTrack, "MSF 5.2.3"},
		{fieldPackaging, inTrack, "MSF 5.2.4"},
		{fieldEventType, inTrack, "MSF 5.2.5"},
		{fieldRole, inTrack, "MSF 5.2.6"},
		{fieldIsLive, inTrack, "MSF 5.2.7"},
		{fieldTargetLatency, inTrack, "MSF 5.2.8"},
		{fieldBuffers, inTrack, "MSF 5.2.9"},
		{"label", inTrack, "MSF 5.2.10"},
		{fieldRenderGroup, inTrack, "MSF 5.2.11"},
		{fieldAltGroup, inTrack, "MSF 5.2.12"},
		{fieldInitRef, inTrack, "MSF 5.2.13"},
		{fieldDepends, inTrack, "MSF 5.2.14"},
		{"template", inTrack, "MSF 5.2.15"},
		{"temporalId", inTrack, "MSF 5.2.16"},
		{"spatialId", inTrack, "MSF 5.2.17"},
		{"codec", inTrack, "MSF 5.2.18"},
		{"mimeType", inTrack, "MSF 5.2.19"},
		{"framerate", inTrack, "MSF 5.2.20"},
		{"timescale", inTrack, "MSF 5.2.21"},
		{"bitrate", inTrack, "MSF 5.2.22"},
		{"avgBitrate", inTrack, "MSF 5.2.23"},
		{"maxGopDuration", inTrack, "MSF 5.2.24"},
		{"maxGroupDuration", inTrack, "MSF 5.2.25"},
		{fieldWidth, inTrack, "MSF 5.2.26"},
		{fieldHeight, inTrack, "MSF 5.2.27"},
		{"samplerate", inTrack, "MSF 5.2.28"},
		{"channelConfig", inTrack, "MSF 5.2.29"},
		{"displayWidth", inTrack, "MSF 5.2.30"},
		{"displayHeight", inTrack, "MSF 5.2.31"},
		{"lang", inTrack, "MSF 5.2.32"},
		{fieldParentName, inTrack, "MSF 5.2.33"},
		{fieldParentNamespace, inTrack, "MSF 5.2.34"},
		{fieldTrackDuration, inTrack, "MSF 5.2.35"},
		{"connectionURI", inTrack, "MSF 5.2.36"},
		{"token", inTrack, "MSF 5.2.37"},
		{fieldEncryptionScheme, inTrack, "MSF 5.2.38"},
		{"cipherSuite", inTrack, "MSF 5.2.39"},
		{"keyId", inTrack, "MSF 5.2.40"},
		{"trackBaseKey", inTrack, "MSF 5.2.41"},
		{"authInfo", inTrack, "MSF 5.2.42"},
		{"accessibility", inTrack, "MSF 5.2.44"},
		// LOCMAF version signaling: locmafVersion up to LOCMAF 0.3, the
		// version key of packagingMetadata from LOCMAF 0.4.
		{fieldLocmafVersion, inTrack, ruleLOCMAF},
		{fieldPackagingMetadata, inTrack, ruleLOCMAF},
		// CMSF track fields.
		{"maxGrpSapStartingType", inTrack, "CMSF 3.5.2.1"},
		{"maxObjSapStartingType", inTrack, "CMSF 3.5.2.2"},
		{fieldCPRefs, inTrack, "CMSF 4.1.2"},
		// initDataList entry fields.
		{"id", inInitData, ruleInitData},
		{"type", inInitData, ruleInitData},
		{fieldInitData, inInitData, ruleInitData},
		// CMSF content protection fields.
		{fieldRefID, inCMSFDRM, "CMSF 4.1.1.1"},
		{"defaultKID", inCMSFDRM, "CMSF 4.1.1.2"},
		{fieldScheme, inCMSFDRM, "CMSF 4.1.1.3"},
		{fieldDRMSystem, inCMSFDRM, "CMSF 4.1.1.4"},
		{"systemID", inDRMSystem, "CMSF 4.1.1.4.1"},
		{"laURL", inDRMSystem, "CMSF 4.1.1.4.2"},
		{"certURL", inDRMSystem, "CMSF 4.1.1.4.3"},
		{fieldAuthzURL, inDRMSystem, "CMSF 4.1.1.4.4"},
		{"pssh", inDRMSystem, "CMSF 4.1.1.4.5"},
		{"robustness", inDRMSystem, "CMSF 4.1.1.4.6"},
	}, nil)
}

// draft02Profile covers draft-ietf-moq-msf-02 and draft-ietf-moq-cmsf-02.
func draft02Profile() *profile {
	return newProfile(2, []fieldRef{
		// Root catalog fields (Table 2).
		{fieldVersion, inRoot, "MSF 5.1.1"},
		{fieldGeneratedAt, inRoot, "MSF 5.1.2"},
		{"isComplete", inRoot, "MSF 5.1.3"},
		{fieldTracks, inRoot, "MSF 5.1.4"},
		{fieldPublishTracks, inRoot, "MSF 5.1.5"},
		{fieldDeltaUpdate, inRoot, "MSF 5.3"},
		{fieldInitDataList, inRoot, ruleInitData},
		{fieldContentProtections, inRoot, "CMSF 5.2.1"},
		{"op", inDeltaOp, "MSF 5.1.6"},
		// Track fields (Table 4).
		{fieldNamespace, inTrack, "MSF 5.2.2"},
		{fieldName, inTrack, "MSF 5.2.3"},
		{fieldPackaging, inTrack, "MSF 5.2.4"},
		{fieldPackagingMetadata, inTrack, "MSF 5.2.5"},
		{fieldEventType, inTrack, "MSF 5.2.6"},
		{fieldRole, inTrack, "MSF 5.2.7"},
		{fieldIsLive, inTrack, "MSF 5.2.8"},
		{fieldTargetLatency, inTrack, "MSF 5.2.9"},
		{fieldBuffers, inTrack, "MSF 5.2.10"},
		{"label", inTrack, "MSF 5.2.11"},
		{fieldRenderGroup, inTrack, "MSF 5.2.12"},
		{fieldAltGroup, inTrack, "MSF 5.2.13"},
		{fieldInitRef, inTrack, "MSF 5.2.14"},
		{fieldDepends, inTrack, "MSF 5.2.15"},
		{"template", inTrack, "MSF 5.2.16"},
		{"temporalId", inTrack, "MSF 5.2.17"},
		{"spatialId", inTrack, "MSF 5.2.18"},
		{"codec", inTrack, "MSF 5.2.19"},
		{"mimeType", inTrack, "MSF 5.2.20"},
		{"framerate", inTrack, "MSF 5.2.21"},
		{"timescale", inTrack, "MSF 5.2.22"},
		{"bitrate", inTrack, "MSF 5.2.23"},
		{"avgBitrate", inTrack, "MSF 5.2.24"},
		{"maxGopDuration", inTrack, "MSF 5.2.25"},
		{"maxGroupDuration", inTrack, "MSF 5.2.26"},
		{fieldWidth, inTrack, "MSF 5.2.27"},
		{fieldHeight, inTrack, "MSF 5.2.28"},
		{"samplerate", inTrack, "MSF 5.2.29"},
		{"channelConfig", inTrack, "MSF 5.2.30"},
		{"displayWidth", inTrack, "MSF 5.2.31"},
		{"displayHeight", inTrack, "MSF 5.2.32"},
		{"lang", inTrack, "MSF 5.2.33"},
		{fieldParentName, inTrack, "MSF 5.2.34"},
		{fieldParentNamespace, inTrack, "MSF 5.2.35"},
		{fieldTrackDuration, inTrack, "MSF 5.2.36"},
		{"connectionURI", inTrack, "MSF 5.2.37"},
		{fieldEncryptionScheme, inTrack, "MSF 5.2.38"},
		{"cipherSuite", inTrack, "MSF 5.2.39"},
		{"keyId", inTrack, "MSF 5.2.40"},
		{"trackBaseKey", inTrack, "MSF 5.2.41"},
		{"authInfo", inTrack, ruleAuthInfo02},
		{"accessibility", inTrack, "MSF 5.2.44"},
		{fieldAccessibleWindowTime, inTrack, "MSF 5.2.45"},
		{"keyframeSpacing", inTrack, "MSF 5.2.46"},
		// CMSF track fields.
		{"maxGrpSapStartingType", inTrack, "CMSF 3.7.4.1"},
		{"maxObjSapStartingType", inTrack, "CMSF 3.7.4.2"},
		{fieldEmsg, inTrack, "CMSF 3.7.5.1"},
		{fieldCPRefs, inTrack, "CMSF 5.2.2"},
		// initDataList entry fields.
		{"id", inInitData, ruleInitData},
		{"type", inInitData, ruleInitData},
		{fieldInitData, inInitData, ruleInitData},
		// CMSF content protection fields.
		{fieldRefID, inCMSFDRM, "CMSF 5.2.1.1"},
		{"defaultKID", inCMSFDRM, "CMSF 5.2.1.2"},
		{fieldScheme, inCMSFDRM, "CMSF 5.2.1.3"},
		{fieldDRMSystem, inCMSFDRM, "CMSF 5.2.1.4"},
		{"systemID", inDRMSystem, "CMSF 5.2.1.4.1"},
		{"laURL", inDRMSystem, "CMSF 5.2.1.4.2"},
		{"certURL", inDRMSystem, "CMSF 5.2.1.4.3"},
		{fieldAuthzURL, inDRMSystem, "CMSF 5.2.1.4.4"},
		{"pssh", inDRMSystem, "CMSF 5.2.1.4.5"},
		{"robustness", inDRMSystem, "CMSF 5.2.1.4.6"},
	}, map[string]removedField{
		"token": {ruleAuthInfo02,
			"the track-level token field was removed in draft-02; publish tracks use authInfo"},
		fieldLocmafVersion: {ruleLOCMAF,
			"locmafVersion was replaced by the version key of packagingMetadata in LOCMAF 0.4 (e.g. \"version=0.4\")"},
	})
}

// formatHints describes the expected form of the fields whose schema
// constraint is a pattern or a bound, keyed by leaf field name.
var formatHints = map[string]string{
	fieldName:            hintTrackName,
	fieldParentName:      hintTrackName,
	fieldNamespace:       hintNamespace,
	fieldParentNamespace: hintNamespace,
	fieldPackagingMetadata: "packagingMetadata MUST be key=value pairs separated by ';', " +
		"with no whitespace, '=' or ';' inside a key or value",
	fieldLocmafVersion: "the LOCMAF packaging version MUST be of the form x.y (e.g. \"0.3\")",
	fieldEmsg:          "emsg MUST contain at least one entry when present",
	fieldInitData:      "the data of a track-property or object-property entry MUST be a property type in hex notation (e.g. \"0x0D\")",
}

const (
	hintTrackName = "a track name MUST NOT be the empty string"
	hintNamespace = "a namespace MUST split at '/' into 1 to 32 non-empty fields " +
		"(not empty, no leading or trailing '/', no \"//\")"
)
