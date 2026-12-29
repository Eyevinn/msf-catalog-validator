// Package draft02 holds the CUE schema for MSF / CMSF catalogs that declare
// a "version" of "draft-02" (draft-ietf-moq-msf-02 and
// draft-ietf-moq-cmsf-02).
//
// CMSF is a superset of MSF: it adds the "cmaf" packaging value, the
// maxGrpSapStartingType / maxObjSapStartingType and emsg track fields, a
// root-level contentProtections array and the track-level
// contentProtectionRefIDs field.
// A single schema therefore covers both formats; whether a catalog is "MSF"
// or "CMSF" follows from the packaging values and DRM fields it actually uses.
//
// The schema also accepts the "locmaf" packaging value from [LOCMAF]. A locmaf
// track signals its LOCMAF packaging version as the version key of
// packagingMetadata; the key itself is checked in Go.
//
// References:
//   [MSF]    draft-ietf-moq-msf-02      - MOQT Streaming Format
//   [CMSF]   draft-ietf-moq-cmsf-02     - CMAF-based MOQT Streaming Format
//   [LOCMAF] draft-einarsson-moq-locmaf-02 - Low Overhead CMAF for Media over
//                                         QUIC (packaging version 0.4)
//
// Design notes
//   - Structs are *open* (`...`): the spec allows producers to add custom
//     fields and requires parsers to ignore unknown fields. Typo detection for
//     near-miss field names is done in Go, not here.
//   - #TrackFields types every track field but requires none. #Track adds the
//     fields every declared track MUST carry (name, packaging, isLive) and the
//     per-(packaging, role) requirements of Section 5.2.4.1 and, for cmaf,
//     CMSF Section 3.7.2. Cloned and updated
//     tracks in a delta update inherit from their parent, so they reuse
//     #TrackFields without those requirements.
//   - The conditional requirements are driven by the hidden `_pkg`, `_role` and
//     `_enc` fields. These mirror packaging/role/encryptionScheme but fall back
//     to a sentinel when the source field is absent, so the `if` guards always
//     see a concrete value instead of failing as "non-concrete".
//   - Reference integrity is enforced here too: initRef must resolve to an
//     initDataList id and each contentProtectionRefIDs entry to a
//     contentProtections refID (see #refCheck). depends is resolved in Go.
package draft02

import "list"

// #Catalog is an independent (complete) catalog object. Delta updates are
// validated against #DeltaCatalog; the caller chooses based on the presence of
// the deltaUpdate field.
#Catalog: {
	// Section 5.1.1 - MSF version. Required.
	version!: string

	// Section 5.1.2 - wallclock generation time (Section 11.6: milliseconds
	// since the Unix epoch).
	generatedAt?: int & >=0

	// Section 5.1.3 - a catalog-level "broadcast complete" flag. It MUST NOT be
	// present when false, so the only legal value is true.
	isComplete?: true

	// Section 5.1.4 - the track array. Required for an independent catalog.
	// Each track is additionally constrained by #refCheck so that its
	// references resolve to entries that actually exist in this catalog.
	tracks!: [...(#Track & #refCheck)]

	// Section 5.1.5 - publish tracks (logs, metrics, QoE). Same shape as tracks.
	publishTracks?: [...(#Track & #refCheck)]

	// Section 5.1.7 - initialization data list. It SHOULD appear after
	// tracks; ordering is not checked (a parsed JSON object does not keep key
	// order).
	initDataList?: [...#InitData]

	// CMSF Section 5.2.1 - root-level DRM descriptions.
	contentProtections?: [...#ContentProtection]

	... // allow custom root-level fields

	// The ids/refIDs declared in this catalog, used for reference resolution.
	// The lists default to empty here, not on the fields themselves: a default
	// on the field would make an invalid entry fail both disjuncts and report
	// spurious errors for the default one.
	let _initList = *initDataList | []
	let _cpList = *contentProtections | []
	let _initIDs = [for d in _initList {d.id}]
	let _cpIDs = [for c in _cpList {c.refID}]

	// Reference domains. A sentinel that cannot appear in real data keeps each
	// domain non-empty when nothing is declared, so an unresolved reference
	// still fails *at the reference field* instead of as a bare empty-set error.
	let _unresolved = "<unresolved-reference>"
	let _initDomain = list.Concat([_initIDs, [if len(_initIDs) == 0 {_unresolved}]])
	let _cpDomain = list.Concat([_cpIDs, [if len(_cpIDs) == 0 {_unresolved}]])

	// #refCheck constrains a track's reference fields against the ids declared
	// above. It is unified onto every track:
	//   - initRef (Section 5.2.14) must equal one of the initDataList ids.
	//   - each contentProtectionRefIDs entry (CMSF Section 5.2.2) must equal one
	//     of the contentProtections refIDs.
	#refCheck: {
		initRef?: or(_initDomain)
		contentProtectionRefIDs?: [...or(_cpDomain)]
		...
	}
}

// #DeltaCatalog is a delta (partial) update. Per Section 5.3 it MUST carry a
// deltaUpdate array with at least one operation and the generatedAt field, and
// no other root catalog field. The "no other root field" half is a Go semantic
// check so the report can explain it clearly.
#DeltaCatalog: {
	generatedAt!: int & >=0
	deltaUpdate!: [#DeltaOp, ...#DeltaOp]
	...
}

// Section 5.1.6 - delta update operations.
#DeltaOp: {
	op!: "add" | "remove" | "clone" | "update"

	if op == "add" {
		tracks!: [...#Track]
	}
	if op == "remove" {
		// A remove entry carries only name (and optionally namespace).
		tracks!: [...#RemoveTrack]
	}
	if op == "clone" {
		tracks!: [...#CloneTrack]
	}
	if op == "update" {
		tracks!: [...#UpdateTrack]
	}
	...
}

#RemoveTrack: close({
	name!:      #TrackName
	namespace?: #Namespace
})

// A cloned track inherits everything from its parent, so the only hard
// requirements are parentName and the new name.
#CloneTrack: #TrackFields & {
	parentName!: #TrackName
	name!:       #TrackName
}

// An updated track names the track it modifies with parentName; the fields it
// carries override the existing values.
#UpdateTrack: #TrackFields & {
	parentName!: #TrackName
}

// -----------------------------------------------------------------------------
// Tracks
// -----------------------------------------------------------------------------

// Section 5.2.4 (Table 5) - allowed packaging values. CMSF adds "cmaf";
// "locmaf" is defined by [LOCMAF].
#Packaging: "loc" | "cmaf" | "locmaf" | "mediatimeline" | "eventtimeline" | "moqlog" | "moqmetrics" | "catalog"

// Section 5.2.3 - a track name MUST NOT be the empty string.
#TrackName: string & !=""

// Section 5.2.2 - a '/'-delimited namespace that yields 1 to 32 non-empty
// fields: not empty, no leading or trailing '/', no "//".
#Namespace: string & =~"^[^/]+(/[^/]+){0,31}$"

// Section 5.2.5 - a semicolon-separated list of key=value pairs. Keys and
// values MUST NOT contain whitespace, '=' or ';'.
#PackagingMetadata: string & =~"^[^\\s=;]+=[^\\s=;]+(;[^\\s=;]+=[^\\s=;]+)*$"

// Section 5.2.39 (Table 9) - cipher suites for "moq-secure-objects".
#CipherSuite: "aes-128-gcm-sha256" | "aes-256-gcm-sha512" | "aes-128-ctr-hmac-sha256-80"

// #Track is a declared track in an independent catalog or an "add" delta op.
#Track: #TrackFields & {
	// Section 5.2.4.1 - name, packaging and isLive are required on every track.
	name!:      #TrackName
	packaging!: #Packaging
	isLive!:    bool

	// Redeclared (they unify with #TrackFields) so that the discriminators
	// below can reference them: CUE resolves references lexically.
	role?:             string
	encryptionScheme?: string

	// --- hidden discriminators -------------------------------------------------
	// Mirror packaging/role/encryptionScheme but fall back to a sentinel when
	// the source field is absent, so the `if` guards below always evaluate
	// against a concrete value. The default marker (*) is on the real field:
	// when it carries a concrete value that value wins; only when it is absent
	// does the sentinel apply.
	_pkg:  *packaging | "__unset__"
	_role: *role | "__unset__"
	_enc:  *encryptionScheme | "__unset__"

	// --- conditional requirements ----------------------------------------------

	// Section 5.2.19 - codec MUST be specified for tracks with an inherent
	// codec, such as audio and video (and the roles that Table 6 lists with a
	// codec). A CMAF track always has one: its sample entry.
	if _role == "audio" || _role == "video" || _role == "audiodescription" || _role == "signlanguage" {
		codec!: string
	}
	if _pkg == "cmaf" || _pkg == "locmaf" {
		codec!: string
	}

	// Section 5.2.23 - bitrate MUST be specified for audio and video tracks.
	if _role == "audio" || _role == "video" {
		bitrate!: int & >0
	}

	// Sections 5.2.29 / 5.2.30 - samplerate and channelConfig MUST accompany
	// tracks with an audio codec.
	if _role == "audio" || _role == "audiodescription" {
		samplerate!:    int & >0
		channelConfig!: string
	}

	// Section 5.2.4.1 (Table 6) and CMSF Section 3.7.2 (Table 3) - loc and cmaf
	// rows beyond the field-level rules above. locmaf has no such rows.
	if (_pkg == "loc" || _pkg == "cmaf") && (_role == "video" || _role == "signlanguage") {
		framerate!: number & >0
	}
	if (_pkg == "loc" || _pkg == "cmaf") && _role == "audiodescription" {
		lang!: string
	}

	// Sections 5.2.6 and 8.3 - eventType is required for eventtimeline
	// packaging. The converse rule ("eventType MUST NOT appear on other
	// packagings") is a Go semantic check.
	if _pkg == "eventtimeline" {
		eventType!: string
	}

	// Section 7.2 - a media timeline track MUST carry depends.
	if _pkg == "mediatimeline" {
		depends!: [...]
	}

	// CMSF Section 3.1 - every cmaf track references its CMAF header in
	// initDataList by initRef. The entry types it may use are checked in Go.
	// [LOCMAF] Section 5 - a locmaf track MUST carry packagingMetadata (with a
	// version key, checked in Go) and initRef.
	if _pkg == "cmaf" || _pkg == "locmaf" {
		initRef!: string
	}
	if _pkg == "locmaf" {
		packagingMetadata!: #PackagingMetadata
	}

	// Section 5.2.39 - cipherSuite MUST be present for "moq-secure-objects".
	if _enc == "moq-secure-objects" {
		cipherSuite!: #CipherSuite
	}
}

// #TrackFields types every track field (Table 4 plus the CMSF fields) but
// requires none of them.
#TrackFields: {
	// Sections 5.2.2 / 5.2.3 - namespace and name. The Full Track Name MUST be
	// unique within the catalog (checked in Go).
	namespace?: #Namespace
	name?:      #TrackName

	// Sections 5.2.4 / 5.2.5 - packaging and its parameters.
	packaging?:         #Packaging
	packagingMetadata?: #PackagingMetadata

	// Section 5.2.6 - event timeline type.
	eventType?: string

	// Section 5.2.7 - track role. Known roles are listed below but custom roles
	// are permitted, so the type stays an open string.
	//   audiodescription | video | audio | mediatimeline | eventtimeline |
	//   caption | subtitle | signlanguage | log | metrics | data | <custom>
	role?: string

	// Section 5.2.8 - whether new objects will be added to this track.
	isLive?: bool

	// Section 5.2.9 - target latency in milliseconds. Mutually exclusive with
	// buffers (checked in Go).
	targetLatency?: int & >=0

	// Section 5.2.10 - target buffer object.
	buffers?: #Buffers

	// Section 5.2.11 - human-readable label.
	label?: string

	// Sections 5.2.12 / 5.2.13 - render and alternate group identifiers.
	renderGroup?: int & >=0
	altGroup?:    int & >=0

	// Section 5.2.14 - reference into initDataList (resolved by #refCheck).
	initRef?: string

	// Section 5.2.15 - dependencies: a String names a track, a Number names a
	// renderGroup (resolved in Go).
	depends?: [...(string | int & >=0)]

	// Section 5.2.16 / 7.4 - media timeline template.
	template?: #Template

	// Sections 5.2.17 / 5.2.18 - SVC layer identifiers.
	temporalId?: int & >=0
	spatialId?:  int & >=0

	// Section 5.2.19 - codec string.
	codec?: string

	// Section 5.2.20 - mime type.
	mimeType?: string

	// Section 5.2.21 - frame rate (may be fractional, e.g. 29.97).
	framerate?: number & >0

	// Section 5.2.22 - timescale.
	timescale?: int & >0

	// Sections 5.2.23 / 5.2.24 - bitrates in bits per second.
	bitrate?:    int & >0
	avgBitrate?: int & >0

	// Sections 5.2.25 / 5.2.26 - durations in milliseconds.
	maxGopDuration?:   int & >=0
	maxGroupDuration?: int & >=0

	// Sections 5.2.27 / 5.2.28 - encoded dimensions.
	width?:  int & >0
	height?: int & >0

	// Sections 5.2.29 / 5.2.30 - audio properties.
	samplerate?:    int & >0
	channelConfig?: string

	// Sections 5.2.31 / 5.2.32 - intended display dimensions.
	displayWidth?:  int & >0
	displayHeight?: int & >0

	// Section 5.2.33 - BCP-47 language tag.
	lang?: string

	// Sections 5.2.34 / 5.2.35 - parent of a cloned or updated track. Only
	// allowed inside a clone or update operation (checked in Go).
	parentName?:      #TrackName
	parentNamespace?: #Namespace

	// Section 5.2.36 - track duration in milliseconds (not when live).
	trackDuration?: int & >=0

	// Section 5.2.37 - publish-track connection endpoint.
	connectionURI?: string

	// Sections 5.2.38-5.2.41 - MoQ Secure Objects encryption.
	encryptionScheme?: string
	cipherSuite?:      string
	keyId?:            string
	trackBaseKey?:     string

	// Section 5.2.42 - authorization requirement (scheme -> config).
	authInfo?: {...}

	// Section 5.2.44 - accessibility descriptors.
	accessibility?: [...#Accessibility]

	// Section 5.2.45 - DVR window behind the live edge, in milliseconds.
	accessibleWindowTime?: int & >=0

	// Section 5.2.46 - objects per keyframe interval.
	keyframeSpacing?: int & >0

	// CMSF Section 3.7.4 - max SAP starting types (0..3).
	maxGrpSapStartingType?: int & >=0 & <=3
	maxObjSapStartingType?: int & >=0 & <=3

	// CMSF Section 3.7.5 - event messages the track may carry. Only allowed on
	// cmaf tracks, with no overlapping entries (both checked in Go).
	emsg?: [...#InbandEvent] & list.MinItems(1)

	// CMSF Section 5.2.2 - references into contentProtections (resolved by
	// #refCheck).
	contentProtectionRefIDs?: [...string]

	... // allow custom track fields
}

#Buffers: {
	target?: int & >=0
	min?:    int & >=0
	max?:    int & >=0
	... // unknown keys MUST be ignored
}

// CMSF Section 3.7.5.1 - one type of inband event message. Without a value,
// the entry matches any value of the scheme.
#InbandEvent: {
	schemeIdUri!: string
	value?:       string
	...
}

#Accessibility: {
	scheme!: string
	value!:  string
	...
}

// Section 7.4.1 - six mandatory values in fixed order: startMediaTime,
// deltaMediaTime, startLocation, deltaLocation, startWallclock, deltaWallclock.
#Template: [number, number, #Location, #Location, number & >=0, number & >=0]

// Section 7.1.1 - an MOQT Location: [Group ID, Object ID].
#Location: [int & >=0, int & >=0]

// -----------------------------------------------------------------------------
// Initialization data
// -----------------------------------------------------------------------------

#InitData: {
	// Section 5.1.7 (Table 3) - unique reference id, type and payload. For the
	// property types the payload is the property type in hex notation.
	id!:   string
	type!: "inline" | "track-property" | "object-property"
	data!: string

	_type: *type | "__unset__"
	if _type == "track-property" || _type == "object-property" {
		data!: =~"^(0[xX])?[0-9a-fA-F]+$"
	}
	...
}

// -----------------------------------------------------------------------------
// Content protection (CMSF Section 5.2)
// -----------------------------------------------------------------------------

#UUID: =~"^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$"

#ContentProtection: {
	refID!: string // unique within the catalog (checked in Go)
	defaultKID!: [...#UUID]
	scheme!:    "cenc" | "cbcs"
	drmSystem!: #DRMSystem
	...
}

// CMSF Section 5.2.1.4 (Table 11).
#DRMSystem: {
	systemID!:   #UUID
	laURL?:      #URLObject
	certURL?:    #URLObject
	authzURL?:   #URLObject
	pssh?:       string
	robustness?: string
	...
}

#URLObject: {
	url!:  string
	type?: string
	...
}
