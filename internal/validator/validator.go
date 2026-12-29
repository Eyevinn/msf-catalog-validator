// Package validator validates MSF (draft-ietf-moq-msf) and CMSF
// (draft-ietf-moq-cmsf) catalogs against version-specific CUE schemas and
// reports, field by field, which parts are not compliant.
//
// Validation has two layers:
//
//   - A CUE schema enforces structure: required fields, value types, allowed
//     enum values, and conditional requirements (for example, an audio track
//     MUST carry samplerate and channelConfig).
//   - A set of Go semantic checks cover rules that CUE expresses poorly:
//     mutually-exclusive fields, unique track names, depends resolution,
//     per-group consistency, and a handful of SHOULD-level recommendations
//     surfaced as warnings.
//
// Each catalog version has its own schema and its own profile of semantic
// rules and specification references (see profile.go).
package validator

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"cuelang.org/go/cue"
	"cuelang.org/go/cue/cuecontext"
	cueerrors "cuelang.org/go/cue/errors"
	cuejson "cuelang.org/go/encoding/json"

	"github.com/Eyevinn/msf-catalog-validator/schemas"
)

// Engine validates catalogs. It is safe for concurrent use after construction.
type Engine struct {
	ctx     *cue.Context
	schemas map[string]*schemaSet // schema version (the catalog's "version" value) -> compiled schema
	// latest is the newest schema version. Delta updates, which carry no
	// version of their own, are validated against it.
	latest string
}

// schemaSet holds the compiled CUE values for one schema version.
type schemaSet struct {
	version string
	profile *profile  // version-specific semantic rules and spec references
	root    cue.Value // #Catalog  (independent catalog)
	delta   cue.Value // #DeltaCatalog
	track   cue.Value // #Track    (used for per-track validation)
	// enumValues maps an enum field's leaf name (e.g. "packaging", "op") to the
	// list of values the schema permits, so a rejected value can be reported
	// alongside the allowed set. Populated from the compiled schema, so it never
	// drifts from the actual constraints.
	enumValues map[string][]string
}

// Recurring field names, factored out to keep references consistent.
const (
	fieldVersion       = "version"
	fieldTracks        = "tracks"
	fieldPublishTracks = "publishTracks"
	fieldDeltaUpdate   = "deltaUpdate"
	fieldGeneratedAt   = "generatedAt"
	fieldInitDataList  = "initDataList"
	fieldInitData      = "data" // the payload of an initDataList entry

	fieldNamespace            = "namespace"
	fieldName                 = "name"
	fieldPackaging            = "packaging"
	fieldPackagingMetadata    = "packagingMetadata"
	fieldEventType            = "eventType"
	fieldRole                 = "role"
	fieldIsLive               = "isLive"
	fieldTargetLatency        = "targetLatency"
	fieldBuffers              = "buffers"
	fieldRenderGroup          = "renderGroup"
	fieldAltGroup             = "altGroup"
	fieldInitRef              = "initRef"
	fieldDepends              = "depends"
	fieldWidth                = "width"
	fieldHeight               = "height"
	fieldParentName           = "parentName"
	fieldParentNamespace      = "parentNamespace"
	fieldTrackDuration        = "trackDuration"
	fieldAccessibleWindowTime = "accessibleWindowTime"
	fieldLocmafVersion        = "locmafVersion"
	fieldCPRefs               = "contentProtectionRefIDs"
	fieldEncryptionScheme     = "encryptionScheme"
	fieldEmsg                 = "emsg"

	fieldContentProtections = "contentProtections"
	fieldRefID              = "refID"
	fieldScheme             = "scheme"
	fieldDRMSystem          = "drmSystem"
	fieldAuthzURL           = "authzURL"
)

// New builds an Engine with all embedded schemas compiled. It returns an error
// if an embedded schema fails to compile (which would be a build-time bug).
func New() (*Engine, error) {
	ctx := cuecontext.New()
	e := &Engine{
		ctx:     ctx,
		schemas: map[string]*schemaSet{},
	}

	for _, s := range schemas.All() {
		ss, err := compileSchema(ctx, s.Version, s.Source)
		if err != nil {
			return nil, fmt.Errorf("compiling %s schema: %w", s.Version, err)
		}
		e.schemas[s.Version] = ss
		e.latest = s.Version
	}

	return e, nil
}

// errNoProfile reports an embedded schema without a semantic profile, a
// build-time bug.
var errNoProfile = errors.New("no semantic profile")

func compileSchema(ctx *cue.Context, version, src string) (*schemaSet, error) {
	p, ok := profiles[version]
	if !ok {
		return nil, fmt.Errorf("%w for schema version %q", errNoProfile, version)
	}
	v := ctx.CompileString(src, cue.Filename(version+"/catalog.cue"))
	if err := v.Err(); err != nil {
		return nil, err
	}
	ss := &schemaSet{
		version: version,
		profile: p,
		root:    v.LookupPath(cue.ParsePath("#Catalog")),
		delta:   v.LookupPath(cue.ParsePath("#DeltaCatalog")),
		track:   v.LookupPath(cue.ParsePath("#Track")),
	}
	for name, val := range map[string]cue.Value{"#Catalog": ss.root, "#DeltaCatalog": ss.delta, "#Track": ss.track} {
		if err := val.Err(); err != nil {
			return nil, fmt.Errorf("looking up %s: %w", name, err)
		}
	}
	ss.enumValues = buildEnumValues(v)
	return ss, nil
}

// buildEnumValues extracts, from the compiled schema, the permitted values of
// the closed-disjunction fields whose violation otherwise produces a bare
// "value is not permitted" error. Reading them from the schema keeps the
// reported lists in sync with the constraints.
func buildEnumValues(root cue.Value) map[string][]string {
	m := map[string][]string{}
	add := func(leaf string, v cue.Value) {
		if vals := disjunctStrings(v); len(vals) > 0 {
			m[leaf] = vals
		}
	}

	// packaging is a named top-level disjunction (#Packaging).
	add("packaging", root.LookupPath(cue.ParsePath("#Packaging")))
	// op, scheme and type are inline disjunctions inside closed definitions.
	add("op", fieldByName(root.LookupPath(cue.ParsePath("#DeltaOp")), "op"))
	add("scheme", fieldByName(root.LookupPath(cue.ParsePath("#ContentProtection")), "scheme"))
	add("type", fieldByName(root.LookupPath(cue.ParsePath("#InitData")), "type"))
	// cipherSuite is constrained only from draft-02 on.
	add("cipherSuite", root.LookupPath(cue.ParsePath("#CipherSuite")))

	return m
}

// disjunctStrings returns the concrete string members of v: the operands of a
// string disjunction (a|b|c), or the single value of a concrete string (such as
// type: "inline"). It returns nil for anything else.
func disjunctStrings(v cue.Value) []string {
	if !v.Exists() {
		return nil
	}
	if op, args := v.Expr(); op == cue.OrOp {
		var out []string
		for _, a := range args {
			out = append(out, disjunctStrings(a)...)
		}
		return out
	}
	if s, err := v.String(); err == nil && v.IsConcrete() {
		return []string{s}
	}
	return nil
}

// fieldByName returns the named field of struct value v, matching regardless of
// the optional ("?") or required ("!") marker. It returns a non-existent value
// when v is not a struct or has no such field.
func fieldByName(v cue.Value, name string) cue.Value {
	iter, err := v.Fields(cue.All())
	if err != nil {
		return cue.Value{}
	}
	for iter.Next() {
		// Selector.String() keeps the "!"/"?" marker and never panics on hidden
		// or non-string labels, unlike Unquoted().
		if strings.TrimRight(iter.Selector().String(), "!?") == name {
			return iter.Value()
		}
	}
	return cue.Value{}
}

// Validate parses and validates a single catalog document. The returned Report
// is always non-nil; a non-nil error is returned only when the input cannot be
// parsed as JSON at all (in which case the Report records the parse error too).
//
// If forceVersion is non-empty it overrides the version dispatch and the
// catalog is validated against that schema version regardless of its own
// version string.
func (e *Engine) Validate(data []byte, forceVersion string) (*Report, error) {
	report := &Report{Findings: []Finding{}}

	// Parse once into a generic structure for version dispatch and for the Go
	// semantic checks.
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		report.addError("", "", "document is not valid JSON: %v", err)
		report.finalize()
		return report, fmt.Errorf("parsing JSON: %w", err)
	}

	docVersion, _ := raw["version"].(string)
	report.Version = docVersion

	_, isDelta := raw[fieldDeltaUpdate]
	if isDelta {
		report.Kind = fieldDeltaUpdate
	} else {
		report.Kind = "catalog"
	}

	// Resolve which schema version to validate against.
	schemaVersion, ok := e.resolveSchema(report, forceVersion, docVersion, isDelta)
	if !ok {
		report.finalize()
		return report, nil
	}
	report.SchemaVersion = schemaVersion
	ss := e.schemas[schemaVersion]

	// Build a CUE value from the input JSON, preserving positions for messages.
	expr, err := cuejson.Extract("catalog.json", data)
	if err != nil {
		report.addError("", "", "could not read JSON document: %v", err)
		report.finalize()
		return report, nil
	}
	dataVal := e.ctx.BuildExpr(expr)

	// Layer 1: CUE structural validation.
	e.runCUE(report, ss, dataVal, isDelta)

	// Layer 2: Go semantic checks.
	runSemanticChecks(report, raw, isDelta, ss.profile)

	report.finalize()
	return report, nil
}

// resolveSchema picks the schema version. It records an info/error finding as
// appropriate and returns ok=false when validation cannot proceed.
func (e *Engine) resolveSchema(report *Report, forceVersion, docVersion string, isDelta bool) (string, bool) {
	if forceVersion != "" {
		if _, known := e.schemas[forceVersion]; !known {
			report.addError("", "", "forced schema version %q is not supported (known: %s)", forceVersion, e.knownVersions())
			return "", false
		}
		// A delta update has no version to compare with, and a missing version
		// is reported by the schema.
		if !isDelta && docVersion != "" && docVersion != forceVersion {
			report.addWarning(fieldVersion, "MSF 5.1.1",
				"the catalog declares version %q but was validated against %q", docVersion, forceVersion)
		}
		return forceVersion, true
	}

	if isDelta {
		// Delta updates carry no version of their own (MSF Section 5.3). If one
		// is (wrongly) present and known, validate against it anyway; the
		// forbidden-field rule is reported by the semantic checks.
		if _, known := e.schemas[docVersion]; known {
			return docVersion, true
		}
		report.addInfo("", "MSF 5.3",
			"delta update has no version field; validating against the latest schema %q unless another one is selected", e.latest)
		return e.latest, true
	}

	if docVersion == "" {
		report.addError(fieldVersion, "MSF 5.1.1", "missing required \"version\" field; cannot select a schema")
		return "", false
	}

	// The version must exactly match a known schema. The "draft-XX" convention
	// (Section 5.1.1) is required; legacy values such as "1" are rejected.
	if _, known := e.schemas[docVersion]; !known {
		report.addError(fieldVersion, "MSF 5.1.1", "unsupported catalog version %q (supported: %s)", docVersion, e.knownVersions())
		return "", false
	}
	return docVersion, true
}

func (e *Engine) knownVersions() string {
	keys := make([]string, 0, len(e.schemas))
	for k := range e.schemas {
		keys = append(keys, strconv.Quote(k))
	}
	slices.Sort(keys)
	return strings.Join(keys, ", ")
}

// runCUE validates the document against the schema, then validates each track
// individually so that one catastrophic error (such as an invalid enum value)
// cannot mask required-field errors on sibling tracks.
func (e *Engine) runCUE(report *Report, ss *schemaSet, dataVal cue.Value, isDelta bool) {
	schemaVal := ss.root
	if isDelta {
		schemaVal = ss.delta
	}

	unified := schemaVal.Unify(dataVal)
	if err := unified.Validate(cue.Concrete(true)); err != nil {
		e.addCUEErrors(report, ss, "", err)
	}

	if isDelta {
		// Per-op track validation mirrors the independent-catalog case below.
		e.validateDeltaTracks(report, ss, dataVal)
		return
	}

	// Independent catalog: validate each declared track in isolation.
	for _, field := range []string{fieldTracks, fieldPublishTracks} {
		list := dataVal.LookupPath(cue.ParsePath(field))
		if !list.Exists() {
			continue
		}
		e.validateTrackList(report, ss, list, field)
	}
}

func (e *Engine) validateTrackList(report *Report, ss *schemaSet, list cue.Value, prefix string) {
	iter, err := list.List()
	if err != nil {
		return
	}
	for i := 0; iter.Next(); i++ {
		elem := iter.Value()
		unified := ss.track.Unify(elem)
		if verr := unified.Validate(cue.Concrete(true)); verr != nil {
			e.addCUEErrors(report, ss, fmt.Sprintf("%s[%d]", prefix, i), verr)
		}
	}
}

func (e *Engine) validateDeltaTracks(report *Report, ss *schemaSet, dataVal cue.Value) {
	ops := dataVal.LookupPath(cue.ParsePath(fieldDeltaUpdate))
	iter, err := ops.List()
	if err != nil {
		return
	}
	for i := 0; iter.Next(); i++ {
		op := iter.Value()
		opName, _ := op.LookupPath(cue.ParsePath("op")).String()
		// Only "add" tracks are full track declarations worth per-track checks.
		if opName != "add" {
			continue
		}
		tracks := op.LookupPath(cue.ParsePath("tracks"))
		if tracks.Exists() {
			e.validateTrackList(report, ss, tracks, fmt.Sprintf("deltaUpdate[%d].tracks", i))
		}
	}
}

// addCUEErrors converts CUE validation errors into findings, collapsing the
// noisy multi-line "empty disjunction" output that enum mismatches produce.
func (e *Engine) addCUEErrors(report *Report, ss *schemaSet, pathPrefix string, err error) {
	for _, ce := range cueerrors.Errors(err) {
		path := joinPath(pathPrefix, ce.Path())
		rule := ss.profile.ref(path)
		msg, enum := cueMessage(ce)

		// Reference fields (initRef, contentProtectionRefIDs) are constrained in
		// the schema to the ids declared in the catalog. A failure there means
		// the reference is dangling; give it a clear message regardless of the
		// underlying CUE error shape (disjunction mismatch or empty-set error).
		// A reference that is required but absent keeps CUE's message.
		if refMsg, ok := referenceMessage(path); ok && msg != msgRequired {
			report.add(Finding{Severity: SeverityError, Path: path, Rule: rule, Message: refMsg})
			continue
		}

		// A value that fails a pattern or bound gets a description of the
		// expected form instead of the bare CUE constraint.
		if hint, ok := formatHints[leafField(path)]; ok {
			if bound := outOfBound(msg); bound != "" {
				value := strings.TrimSuffix(msg, bound)
				report.add(Finding{Severity: SeverityError, Path: path, Rule: rule, Message: value + ": " + hint})
				continue
			}
		}

		if enum {
			report.add(Finding{Severity: SeverityError, Path: path, Rule: rule,
				Message: enumMessage(ss.enumValues[leafField(path)])})
			continue
		}
		report.add(Finding{Severity: SeverityError, Path: path, Rule: rule, Message: msg})
	}
}

// enumMessage describes an enum violation. When the permitted values are known
// it lists them; otherwise it falls back to a generic message.
func enumMessage(allowed []string) string {
	if len(allowed) == 0 {
		return "value is not permitted here (does not match any allowed value for this field)"
	}
	quoted := make([]string, len(allowed))
	for i, v := range allowed {
		quoted[i] = strconv.Quote(v)
	}
	return "value is not permitted here; allowed values: " + strings.Join(quoted, ", ")
}

// referenceMessage returns a tailored message for catalog reference fields whose
// value does not resolve to a declared id, and ok=true when path is such a field.
func referenceMessage(path string) (msg string, ok bool) {
	switch leafField(path) {
	case fieldInitRef:
		return "initRef does not resolve to any id declared in initDataList", true
	case fieldCPRefs:
		return "contentProtectionRefIDs entry does not resolve to any refID declared in contentProtections", true
	}
	return "", false
}

// msgRequired is CUE's message for a required field that is absent.
const msgRequired = "field is required but not present"

// outOfBound returns the parenthesized suffix of a CUE bound violation such as
// `invalid value "a//b" (out of bound =~"...")` or
// `invalid value [] (does not satisfy list.MinItems(1))`, or "" when msg is not
// one.
func outOfBound(msg string) string {
	for _, start := range []string{" (out of bound ", " (does not satisfy "} {
		if i := strings.Index(msg, start); i >= 0 && strings.HasSuffix(msg, ")") {
			return msg[i:]
		}
	}
	return ""
}

// cueMessage renders a CUE error's message without position noise and flags the
// disjunction/enum case so the caller can emit a single clean finding.
func cueMessage(ce cueerrors.Error) (msg string, isEnum bool) {
	format, args := ce.Msg()
	m := fmt.Sprintf(format, args...)
	if strings.Contains(m, "empty disjunction") || strings.HasPrefix(m, "conflicting values") {
		return m, true
	}
	return m, false
}

// joinPath converts a CUE path (where list indices appear as their own
// segments) into bracketed notation: ["tracks","0","samplerate"] becomes
// "tracks[0].samplerate". A non-empty prefix is prepended.
func joinPath(prefix string, segs []string) string {
	var b strings.Builder
	b.WriteString(prefix)
	for _, s := range segs {
		if strings.HasPrefix(s, "#") {
			// Skip CUE definition selectors (e.g. "#Catalog", "#Track") that
			// appear in paths when validating against a definition.
			continue
		}
		if isIndex(s) {
			b.WriteString("[")
			b.WriteString(s)
			b.WriteString("]")
			continue
		}
		if b.Len() > 0 {
			b.WriteString(".")
		}
		b.WriteString(s)
	}
	return b.String()
}

func isIndex(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
