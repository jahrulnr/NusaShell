package migration

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"time"
)

const FormatVersion = 1
const SourceKind = "nusamation"

type StorageIdentity struct {
	Path   string
	Volume string
	File   string
}

type SourceFingerprint struct {
	DBSHA256         string
	ManifestSHA256   string
	SecretKeyHMAC    string
	SecretKeyPresent bool
	SchemaVersion    int
}

type SourceRef struct {
	Kind    string
	IDParts []string
}

type TargetRef struct {
	Kind string
	ID   string
}

type Selection struct {
	Requested []SurfaceID
	Effective []SurfaceID
}

type Issue struct {
	Code      string
	Source    *SourceRef
	Field     string
	Message   string
	Retryable bool
}

type Counts struct {
	Source      int64
	Imported    int64
	Skipped     int64
	Unsupported int64
	Failed      int64
	Blocked     int64
}

type SurfaceResult struct {
	State  string
	Counts Counts
	Issues []Issue
}

type VerifyCheck struct {
	Surface  string
	Name     string
	Status   string
	Expected any
	Actual   any
}

type VerifyResult struct {
	Status string
	Checks []VerifyCheck
}

type SourceDescriptor struct {
	Kind          string
	Root          string
	SchemaVersion int
	Fingerprint   SourceFingerprint
}

type TargetDescriptor struct {
	Identity       StorageIdentity
	StorageRoot    string
	WorkspaceRoot  string
	WorkspaceChild string
}

// Artifacts records immutable prior receipt revisions. Current control-file
// locations are storage-format concerns owned by infrastructure.
type Artifacts struct {
	PreviousRevisions []int64
}

type Receipt struct {
	FormatVersion int
	MigrationID   string
	Revision      int64
	Status        string
	Source        SourceDescriptor
	Target        TargetDescriptor
	Selection     Selection
	PlanDigest    string
	StartedAt     time.Time
	UpdatedAt     time.Time
	FinishedAt    *time.Time
	Surfaces      map[SurfaceID]SurfaceResult
	Verify        VerifyResult
	Artifacts     Artifacts
	Warnings      []string
}

type IDBinding struct {
	Source       SourceRef
	Target       TargetRef
	Status       string
	ObjectDigest string
}

type IDMap struct {
	FormatVersion int
	MigrationID   string
	PlanDigest    string
	UpdatedAt     time.Time
	Bindings      []IDBinding
}

type LedgerEntry struct {
	FormatVersion int
	MigrationID   string
	Seq           int64
	At            time.Time
	Surface       string
	Source        SourceRef
	Target        TargetRef
	Operation     string
	State         string
	PlanDigest    string
	ObjectDigest  string
	Code          string
	Message       string
}

type MigrationMarker struct {
	FormatVersion int
	MigrationID   string
	Target        StorageIdentity
	StartedAt     time.Time
	Status        string
}

type SourceSnapshot struct {
	Root           string
	SchemaVersion  int
	Fingerprint    SourceFingerprint
	PlanDigest     string
	Counts         map[SurfaceID]Counts
	Issues         map[SurfaceID][]Issue
	WorkspacePaths []string
}

type TargetConfig struct {
	ConfigPath           string
	ConfigExists         bool
	StorageRoot          string
	WorkspaceRoot        string
	WorkspaceChild       string
	WorkspaceChildExists bool
}

type TargetInspection struct {
	Empty        bool
	OtherContent bool
	Marker       *MigrationMarker
	Receipt      *Receipt
	IDMap        *IDMap
	Ledger       []LedgerEntry
}

func NewSurfaceResults() map[SurfaceID]SurfaceResult {
	results := make(map[SurfaceID]SurfaceResult, len(AllSurfaces()))
	for _, surface := range AllSurfaces() {
		results[surface] = SurfaceResult{State: SurfaceNotSelected, Issues: []Issue{}}
	}
	return results
}

func (r Receipt) ImportedTotal() int64 {
	var total int64
	for _, result := range r.Surfaces {
		total += result.Counts.Imported
	}
	return total
}

func (r SourceRef) Canonical() ([]byte, error) {
	if err := validSourceRef(r); err != nil {
		return nil, err
	}
	var out bytes.Buffer
	writeLengthPrefixed(&out, []byte(r.Kind))
	var count [8]byte
	binary.BigEndian.PutUint64(count[:], uint64(len(r.IDParts)))
	out.Write(count[:])
	for _, part := range r.IDParts {
		writeLengthPrefixed(&out, []byte(part))
	}
	return out.Bytes(), nil
}

func (r SourceRef) Key() (string, error) {
	canonical, err := r.Canonical()
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(canonical)
	return hex.EncodeToString(sum[:]), nil
}

func writeLengthPrefixed(out *bytes.Buffer, value []byte) {
	var size [4]byte
	binary.BigEndian.PutUint32(size[:], uint32(len(value)))
	out.Write(size[:])
	out.Write(value)
}
