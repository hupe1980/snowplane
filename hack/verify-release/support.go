package main

import "encoding/json"

// Release packaging can verify schemas, but cannot confer live support. Only
// a separately reviewed run for this exact revision can fill a live cell.
type supportTable struct {
	identity
	Kinds            map[string]supportRow `json:"kinds"`
	PilotReady       bool                  `json:"pilotReady"`
	SchemaEvidence   string                `json:"schemaEvidence"`
	LiveAccountCount int                   `json:"liveAccountCount"`
	LiveLayout       string                `json:"liveLayout"`
}

type supportRow struct {
	Schema           string            `json:"schema"`
	LocalIntegration string            `json:"localIntegration"`
	Live             map[string]string `json:"live"`
}

const (
	unsupported = "unsupported"
	unverified  = "unverified"
)

func support(id identity, kinds []string) supportTable {
	table := supportTable{identity: id, SchemaEvidence: bundleName, LiveLayout: "none", Kinds: make(map[string]supportRow, len(kinds))}
	for _, kind := range kinds {
		ops := map[string]string{}
		for _, operation := range []string{"observe", "create", "adopt", "targetedEdit", "drift", "retain", "drop"} {
			ops[operation] = unverified
		}
		switch kind {
		case "Database", "Schema", "SharedDatabase", "SecondaryDatabase":
			ops["drop"] = unsupported
			ops["blockedDrop"] = unverified
		case "DBTProject":
			for op := range ops {
				if op != "observe" {
					ops[op] = unsupported
				}
			}
		case "Streamlit":
			ops["automaticActivation"] = unsupported
		}
		table.Kinds[kind] = supportRow{Schema: "verified", LocalIntegration: unverified, Live: ops}
	}
	return table
}

// The prerelease path accepts only its own schema evidence. Reject edited
// support rows even if somebody recalculates the artifact checksums.
func checkSupport(id identity, dir string, kinds []string, write bool) error {
	table, err := json.MarshalIndent(support(id, kinds), "", "  ")
	if err != nil {
		return err
	}
	return checkOrWrite(dir, supportName, append(table, '\n'), write)
}
