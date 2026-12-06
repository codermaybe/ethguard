package specsync

import "github.com/codermaybe/ethguard/internal/rpcschema"

// generatedAuditFixture describes the full version 2 audit document so the
// isolated generation test retains readJSON's unknown-field checks. The
// generator is package main; this independent fixture records its wire contract.
type generatedAuditFixture struct {
	DataExceptions []rpcschema.DataException   `json:"dataExceptions"`
	Source         rpcschema.SourceMetadata    `json:"source"`
	Inventory      []rpcschema.InventoryMethod `json:"upstreamInventory"`
	Coverage       []struct {
		Method           string   `json:"method"`
		Upstream         bool     `json:"upstreamExists"`
		ResultCollected  bool     `json:"resultCollected"`
		RequestCollected bool     `json:"requestCollected"`
		ResultGenerated  bool     `json:"resultGenerated"`
		RequestGenerated []string `json:"requestGenerated"`
		ExclusionReason  string   `json:"exclusionReason,omitempty"`
	} `json:"coverage"`
	FormatVersion  int                         `json:"formatVersion"`
	Version        string                      `json:"version"`
	ManifestSHA256 string                      `json:"manifestSHA256"`
	Errata         []rpcschema.AppliedErratum  `json:"errata"`
	RequestRoots   []rpcschema.SchemaSelection `json:"requestRoots"`
	Roots          []struct {
		Path   string `json:"path"`
		SHA256 string `json:"effectiveSchemaSHA256"`
	} `json:"roots"`
	Scalars []struct {
		Name       string `json:"name"`
		Pattern    string `json:"inputPattern,omitempty"`
		Normalizer string `json:"normalizer,omitempty"`
		Validator  string `json:"validator"`
		Policy     string `json:"representationPolicy"`
	} `json:"scalarPolicies"`
	Usages []struct {
		Path        string `json:"path"`
		Role        string `json:"role"`
		Pattern     string `json:"sourcePattern,omitempty"`
		Native      string `json:"native,omitempty"`
		Normalizer  string `json:"normalizer,omitempty"`
		Policy      string `json:"representationPolicy,omitempty"`
		Object      string `json:"objectPolicy,omitempty"`
		KeepStrings bool   `json:"keepStrings,omitempty"`
	} `json:"schemaPolicies"`
	Types []struct {
		Basis   string   `json:"basis"`
		Name    string   `json:"name"`
		Kind    string   `json:"kind"`
		Target  string   `json:"aliasTarget,omitempty"`
		Sources []string `json:"sources"`
		Fields  []struct {
			JSON     string `json:"json"`
			Go       string `json:"go"`
			Type     string `json:"type"`
			Required bool   `json:"required"`
		} `json:"fields,omitempty"`
	} `json:"publicTypes"`
	Results []struct {
		Method         string `json:"method"`
		Source         string `json:"source"`
		Constructor    string `json:"constructor"`
		ReturnType     string `json:"returnType"`
		ValueValidator string `json:"valueValidator,omitempty"`
	} `json:"resultConstructors"`
	Constraints []struct {
		Path        string         `json:"path"`
		Role        string         `json:"role"`
		Constraints map[string]any `json:"constraints"`
		Guarantee   string         `json:"guarantee"`
		Model       string         `json:"publicType,omitempty"`
	} `json:"schemaConstraints"`
	Exclusions         map[string]string `json:"excludedResultMethods"`
	RuntimeConsumption string            `json:"runtimeConsumption"`
	GeneratedSHA256    string            `json:"generatedSHA256"`
	ResponseSHA256     map[string]string `json:"responseGeneratedSHA256,omitempty"`
}
