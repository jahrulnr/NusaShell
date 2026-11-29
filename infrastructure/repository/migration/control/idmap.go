package control

import (
	"encoding/json"
	"fmt"
	"time"
)

const (
	BindingReserved  = "reserved"
	BindingCommitted = "committed"
)

type IDBinding struct {
	Source       SourceRef `json:"source"`
	Target       TargetRef `json:"target"`
	Status       string    `json:"status"`
	ObjectDigest string    `json:"objectDigest,omitempty"`
}

type IDMap struct {
	FormatVersion int         `json:"formatVersion"`
	MigrationID   string      `json:"migrationId"`
	PlanDigest    string      `json:"planDigest"`
	UpdatedAt     time.Time   `json:"updatedAt"`
	Bindings      []IDBinding `json:"bindings"`
}

func (m IDMap) Validate() error {
	if m.FormatVersion != FormatVersion {
		return fmt.Errorf("formatVersion = %d, want %d", m.FormatVersion, FormatVersion)
	}
	if !validMigrationID(m.MigrationID) {
		return fmt.Errorf("migrationId must be 32 lowercase hexadecimal characters")
	}
	if !validDigest(m.PlanDigest) {
		return fmt.Errorf("planDigest must be 64 lowercase hexadecimal characters")
	}
	if m.UpdatedAt.IsZero() {
		return fmt.Errorf("updatedAt must be a date-time")
	}
	if m.Bindings == nil {
		return fmt.Errorf("bindings must be an array")
	}
	sources := make(map[string]bool, len(m.Bindings))
	targets := make(map[string]bool, len(m.Bindings))
	for i, binding := range m.Bindings {
		if err := binding.Validate(); err != nil {
			return fmt.Errorf("bindings[%d]: %w", i, err)
		}
		sourceKey, _ := binding.Source.Key()
		targetKey := binding.Target.Kind + "\x00" + binding.Target.ID
		if sources[sourceKey] {
			return fmt.Errorf("bindings[%d] duplicates a source identity", i)
		}
		if targets[targetKey] {
			return fmt.Errorf("bindings[%d] duplicates a target identity", i)
		}
		sources[sourceKey] = true
		targets[targetKey] = true
	}
	return nil
}

func (b IDBinding) Validate() error {
	if err := validSourceRef(b.Source); err != nil {
		return err
	}
	if err := validTargetRef(b.Target); err != nil {
		return err
	}
	switch b.Status {
	case BindingReserved, BindingCommitted:
	default:
		return fmt.Errorf("status %q is invalid", b.Status)
	}
	if b.ObjectDigest != "" && !validDigest(b.ObjectDigest) {
		return fmt.Errorf("objectDigest must be 64 lowercase hexadecimal characters")
	}
	return nil
}

func MarshalIDMap(idMap IDMap) ([]byte, error) {
	if err := idMap.Validate(); err != nil {
		return nil, validationError("MIGRATION_RECEIPT_CORRUPT", "ID map", err)
	}
	if err := DomainIDMap(idMap).Validate(); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(idMap)
	if err != nil {
		return nil, validationError("MIGRATION_RECEIPT_CORRUPT", "ID map", err)
	}
	return raw, nil
}

func UnmarshalIDMap(raw []byte) (IDMap, error) {
	var idMap IDMap
	if err := decodeStrict(raw, &idMap); err != nil {
		return IDMap{}, validationError("MIGRATION_RECEIPT_CORRUPT", "ID map", err)
	}
	if err := idMap.Validate(); err != nil {
		return IDMap{}, validationError("MIGRATION_RECEIPT_CORRUPT", "ID map", err)
	}
	if err := DomainIDMap(idMap).Validate(); err != nil {
		return IDMap{}, err
	}
	return idMap, nil
}
