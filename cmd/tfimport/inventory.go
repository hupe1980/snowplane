package main

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	kjson "sigs.k8s.io/json"
)

// This is deliberately the raw state shape, not terraform show -json.
type stateV4 struct {
	Version          int             `json:"version"`
	Lineage          string          `json:"lineage"`
	Serial           *int64          `json:"serial"`
	Resources        []resource      `json:"resources"`
	TerraformVersion string          `json:"terraform_version"`
	Outputs          json.RawMessage `json:"outputs"`
	Checks           json.RawMessage `json:"check_results"`
}

type resource struct {
	Module    string     `json:"module"`
	Mode      string     `json:"mode"`
	Type      string     `json:"type"`
	Name      string     `json:"name"`
	Provider  string     `json:"provider"`
	Instances []instance `json:"instances"`
}

type instance struct {
	Index      any    `json:"index_key"`
	Deposed    string `json:"deposed"`
	Status     string `json:"status"`
	Attributes any    `json:"attributes"`
	// Metadata specific to the originating provider and Terraform lifecycle.
	SchemaVersion         int             `json:"schema_version"`
	SensitiveAttributes   json.RawMessage `json:"sensitive_attributes"`
	Private               json.RawMessage `json:"private"`
	Dependencies          []string        `json:"dependencies"`
	CreateBeforeDestroy   bool            `json:"create_before_destroy"`
	Identity              json.RawMessage `json:"identity"`
	IdentitySchemaVersion int             `json:"identity_schema_version"`
}

// Only this type may be written to the console.
type summary struct {
	Version      int            `json:"version"`
	Outcome      string         `json:"outcome"`
	Instances    int            `json:"instances"`
	Converted    int            `json:"converted"`
	ExcludedData int            `json:"excludedData"`
	Blocked      int            `json:"blocked"`
	Objects      int            `json:"objects"`
	Reasons      map[string]int `json:"reasons"`
}

type inventory struct {
	Summary        summary  `json:"summary"`
	Lineage        string   `json:"lineage,omitempty"`
	Serial         *int64   `json:"serial,omitempty"`
	SourceProvider string   `json:"sourceProvider"`
	ProviderRef    string   `json:"providerRef"`
	Namespace      string   `json:"namespace"`
	Limitations    []string `json:"limitations"`
	Entries        []entry  `json:"entries"`
}

type entry struct {
	Address     string   `json:"address"`
	Disposition string   `json:"disposition"`
	Targets     []target `json:"targets"`
	reason      string
}

type target struct {
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
	// Exact identifier components in scope order, without SQL quoting.
	Identity []string `json:"identity"`
	parent   string
	document map[string]any
}

const (
	databaseType  = "snowflake_database"
	warehouseType = "snowflake_warehouse"
	schemaType    = "snowflake_schema"
	grantType     = "snowflake_grant_privileges_to_account_role"
	labelPattern  = `[\pL_][\pL\pN_-]*`
	modulePart    = `module\.` + labelPattern + `(?:\[(?:0|[1-9][0-9]*|"(?:[^"\\]|\\.)*")\])?`
)

var (
	labelRE       = regexp.MustCompile("^" + labelPattern + "$")
	moduleIndexRE = regexp.MustCompile(`\[([0-9]+|"(?:[^"\\]|\\.)*")\]`)
	moduleRE      = regexp.MustCompile("^" + modulePart + `(?:\.` + modulePart + `)*$`)
	providerRE    = regexp.MustCompile(`^provider\["registry\.(?:terraform\.io|opentofu\.org)/(?:snowflakedb|snowflake-labs)/snowflake"\](?:\.` + labelPattern + `)?$`)
)

// State stores instance keys as raw values and module paths as HCL.
// Render printable characters literally and escape template introducers.
// Go's quoted strings also allow escapes that HCL cannot parse.
func hclKey(key string) string {
	var b strings.Builder
	b.Grow(len(key) + 2)
	b.WriteByte('"')
	for i, r := range key {
		switch {
		case r == '\n' || r == '\r' || r == '\t' || r == '"' || r == '\\':
			quoted := strconv.Quote(string(r))
			b.WriteString(quoted[1 : len(quoted)-1])
		case (r == '$' || r == '%') && strings.HasPrefix(key[i+1:], "{"):
			b.WriteRune(r)
			b.WriteRune(r)
		case strconv.IsPrint(r):
			b.WriteRune(r)
		case r <= 0xffff:
			fmt.Fprintf(&b, `\u%04x`, r)
		default:
			fmt.Fprintf(&b, `\U%08x`, r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

func validModule(path string) bool {
	if !moduleRE.MatchString(path) {
		return false
	}
	for _, m := range moduleIndexRE.FindAllStringSubmatch(path, -1) {
		key := m[1]
		if key[0] != '"' {
			if _, err := strconv.ParseInt(key, 10, 64); err != nil {
				return false
			}
			continue
		}
		value, err := strconv.Unquote(key)
		if err != nil {
			return false
		}
		value = strings.ReplaceAll(strings.ReplaceAll(value, "$${", "${"), "%%{", "%{")
		if hclKey(value) != key {
			return false
		}
	}
	return true
}

func address(res resource, inst instance) (string, bool) {
	if !labelRE.MatchString(res.Type) || !labelRE.MatchString(res.Name) {
		return "", false
	}
	var addr string
	if res.Module != "" {
		if !validModule(res.Module) {
			return "", false
		}
		addr = res.Module + "."
	}
	if res.Mode == "data" {
		addr += "data."
	}
	addr += res.Type + "." + res.Name
	switch key := inst.Index.(type) {
	case nil:
	case int64:
		if key < 0 {
			return "", false
		}
		addr += "[" + strconv.FormatInt(key, 10) + "]"
	case string:
		addr += "[" + hclKey(key) + "]"
	default:
		return "", false
	}
	return addr, true
}

func review(raw []byte, opts options) inventory {
	inv := inventory{ProviderRef: opts.provider, Namespace: opts.namespace,
		Summary: summary{Version: 1, Outcome: "blocked", Reasons: make(map[string]int)},
		Limitations: []string{
			"Offline observation only. Verify the account, role, current state and every target independently.",
			"Provider metadata, computed outputs and Terraform timeouts are excluded.",
			"One database grant becomes one object per explicit privilege. The grantee must already exist.",
		},
	}
	s := &inv.Summary
	var state stateV4
	if strict, err := kjson.UnmarshalStrict(raw, &state); err != nil || len(strict) > 0 || !utf8.Valid(raw) || state.Version != 4 || state.Resources == nil || (state.Serial != nil && *state.Serial < 0) {
		s.Reasons["invalidState"] = 1
		return inv
	}
	inv.Serial = state.Serial
	inv.Lineage = state.Lineage
	providers := make(map[string]bool)
	for _, res := range state.Resources {
		if res.Instances == nil {
			s.Reasons["invalidResource"]++
		}
		if res.Mode == "managed" && len(res.Instances) > 0 {
			providers[res.Provider] = true
		}
	}
	for _, res := range state.Resources {
		for _, inst := range res.Instances {
			addr, ok := address(res, inst)
			row := entry{Address: addr, Targets: []target{}}
			attrs, _ := inst.Attributes.(map[string]any)
			switch {
			case !ok:
				row.reason = "invalidAddress"
			case inst.Deposed != "":
				row.reason = "deposed"
			case inst.Status != "":
				row.reason = "invalidStatus"
			case res.Mode == "data":
				row.Disposition = "excludedData"
			case res.Mode != "managed":
				row.reason = "unknownMode"
			case len(providers) > 1:
				row.reason = "multipleProviders"
			case !providerRE.MatchString(res.Provider):
				row.reason = "invalidProvider"
			case attrs == nil:
				row.reason = "missingAttributes"
			default:
				inv.SourceProvider = res.Provider
				row.Targets, row.reason = convert(res.Type, attrs, opts)
			}
			inv.Entries = append(inv.Entries, row)
		}
	}
	inv.resolve()
	s.Instances = len(inv.Entries)
	for i := range inv.Entries {
		row := &inv.Entries[i]
		switch {
		case row.reason != "":
			row.Disposition = "blocked"
			s.Blocked++
			s.Reasons[row.reason]++
		case row.Disposition == "excludedData":
			s.ExcludedData++
		default:
			row.Disposition = "converted"
			s.Converted++
			s.Objects += len(row.Targets)
		}
	}
	if s.Converted == 0 && s.Blocked == 0 {
		s.Reasons["noManagedObjects"]++
	}
	if len(s.Reasons) == 0 {
		s.Outcome = "published"
	}
	slices.SortFunc(inv.Entries, func(a, b entry) int { return strings.Compare(a.Address, b.Address) })
	return inv
}

// Mark both sides of any collision. Parent matching uses exact external names,
// so normalization can never redirect a schema or a grant to another database.
func (inv *inventory) resolve() {
	seen := make(map[string]*entry)
	claim := func(key, reason string, row *entry) {
		if first := seen[key]; first != nil {
			if first.reason == "" {
				first.reason = reason
			}
			if row.reason == "" {
				row.reason = reason
			}
			return
		}
		seen[key] = row
	}
	for i := range inv.Entries {
		row := &inv.Entries[i]
		if row.Address != "" {
			claim("address/"+row.Address, "duplicateAddress", row)
		}
		for _, obj := range row.Targets {
			claim(fmt.Sprintf("external/%s/%q", obj.Kind, obj.Identity), "duplicateTarget", row)
			claim("kubernetes/"+obj.Kind+"/"+obj.Name, "nameCollision", row)
		}
	}
	dbs := make(map[string]bool)
	for _, row := range inv.Entries {
		if row.reason == "" && len(row.Targets) == 1 && row.Targets[0].Kind == "Database" {
			dbs[row.Targets[0].Identity[0]] = true
		}
	}
	for i := range inv.Entries {
		row := &inv.Entries[i]
		for _, obj := range row.Targets {
			if row.reason == "" && obj.parent != "" && !dbs[obj.parent] {
				row.reason = "missingDatabase"
			}
		}
	}
}
