package drift

import (
	"slices"
	"strings"

	api "github.com/hupe1980/snowplane/api/v1alpha1"
)

// Only static paths are eligible for projection. Never copy a detector's
// desired value, actual value or a dynamically generated field name.
var paths = map[string]string{
	"SCHEMA": "schemaRef", "MAIN_FILE": "mainFile", "QUERY_WAREHOUSE": "warehouseName", "QUERY_WAREHOUSE_REF": "warehouseRef",
	"TITLE": "title", "EXTERNAL_ACCESS_INTEGRATIONS": "externalAccessIntegrations",
	"NAME": "name", "DATABASE": "databaseRef", "TRANSIENT": "transient",
	"COMMENT": "comment", "DATA_RETENTION_TIME_IN_DAYS": "dataRetentionTimeInDays",
	"MAX_DATA_EXTENSION_TIME_IN_DAYS": "maxDataExtensionTimeInDays",
	"MANAGED_ACCESS":                  "managedAccess", "REPLACE_INVALID_CHARACTERS": "replaceInvalidCharacters",
	"WAREHOUSE_TYPE": "warehouseType", "WAREHOUSE_SIZE": "warehouseSize", "AUTO_RESUME": "autoResume", "AUTO_SUSPEND": "autoSuspend",
	"SCALING_POLICY": "scalingPolicy", "MIN_CLUSTER_COUNT": "minClusterCount", "MAX_CLUSTER_COUNT": "maxClusterCount",
	"MAX_CONCURRENCY_LEVEL": "maxConcurrencyLevel", "ENABLE_QUERY_ACCELERATION": "enableQueryAcceleration",
	"QUERY_ACCELERATION_MAX_SCALE_FACTOR": "queryAccelerationMaxScaleFactor",
	"STATEMENT_TIMEOUT_IN_SECONDS":        "statementTimeoutInSeconds", "STATEMENT_QUEUED_TIMEOUT_IN_SECONDS": "statementQueuedTimeoutInSeconds",
	"RESOURCE_MONITOR": "resourceMonitor", "GENERATION": "generation", "RESOURCE_CONSTRAINT": "resourceConstraint",
	"DEFAULT_DDL_COLLATION": "defaultDDLCollation", "CATALOG": "catalog", "EXTERNAL_VOLUME": "externalVolume",
	"STORAGE_SERIALIZATION_POLICY": "storageSerializationPolicy", "LOG_LEVEL": "logLevel", "METRIC_LEVEL": "metricLevel", "TRACE_LEVEL": "traceLevel",
}

// Comparison outcomes in increasing order of precedence.
const (
	Match      = "Match"
	Change     = "Change"
	Incomplete = "Incomplete"
	Conflict   = "Conflict"
)

// Project gives immutable conflicts precedence over incomplete evidence and
// incomplete evidence precedence over mutable changes. The path limit and
// static ASCII vocabulary keep the whole JSON document below 4096 bytes.
func Project(generation int64, result *Result, missing []string) *api.Comparison {
	c := &api.Comparison{ObservedGeneration: generation, Outcome: Match}
	add := func(key string) bool {
		path, known := paths[key]
		if !known || len(path) > 90 || strings.ContainsAny(path, "\\\"") {
			return false
		}
		c.Fields = append(c.Fields, "spec."+path)
		return true
	}
	if result == nil {
		return &api.Comparison{ObservedGeneration: generation, Outcome: Incomplete}
	}
	if len(result.Changes) > 0 {
		c.Outcome = Change
	}
	for _, diff := range result.Changes {
		if !add(diff.Field) {
			c.Outcome = Incomplete
		}
	}
	for _, key := range missing {
		add(key)
		c.Outcome = Incomplete
	}
	if result.HasImmutableViolation {
		c.Outcome = Conflict
	}
	slices.Sort(c.Fields)
	c.Fields = slices.Compact(c.Fields)
	if len(c.Fields) > 32 {
		c.Fields = c.Fields[:32]
		c.Truncated = true
	}
	return c
}
