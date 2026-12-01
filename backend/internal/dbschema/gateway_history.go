package dbschema

// The integration lineage used versions 7/8 that were already occupied in the
// enterprise fork. Preserve both published ledgers without rewriting rows:
// only the exact integration fingerprints are recognized, and only while the
// immutable fork migrations and the relocated, idempotent expansions are all
// registered. Versions 19/20 converge both histories onto the current schema.
func isHistoricalGatewayIntegrationChecksum(registry []Migration, row Applied) bool {
	if row.Dirty || row.Phase != PhaseExpand {
		return false
	}
	switch row.Version {
	case 7:
		if row.Name != "add-gateway-integration-schema" || row.Checksum != "tokenhub-schema-gateway-integration-v1" {
			return false
		}
	case 8:
		if row.Name != "complete-gateway-integration-schema" || row.Checksum != "tokenhub-schema-gateway-integration-storage-v1" {
			return false
		}
	default:
		return false
	}
	required := map[int64]struct {
		name, checksum string
		dialect        Dialect
	}{
		7:  {"add-gateway-control-plane-schema-sqlite", "tokenhub-schema-gateway-control-plane-sqlite-v1", DialectSQLite},
		8:  {"add-gateway-control-plane-schema-postgres", "tokenhub-schema-gateway-control-plane-postgres-v1", DialectPostgres},
		19: {"add-gateway-integration-schema", "tokenhub-schema-gateway-integration-v1", ""},
		20: {"complete-gateway-integration-schema", "tokenhub-schema-gateway-integration-storage-v1", ""},
	}
	for _, migration := range registry {
		expected, ok := required[migration.Version]
		if !ok {
			continue
		}
		if migration.Name != expected.name || migration.Checksum() != expected.checksum || migration.Dialect != expected.dialect || migration.Phase != PhaseExpand {
			return false
		}
		delete(required, migration.Version)
	}
	return len(required) == 0
}
