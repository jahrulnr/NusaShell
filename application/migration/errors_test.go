package migration

import (
	"errors"
	"strings"
	"testing"

	domain "github.com/jahrulnr/nusashell/infrastructure/domain/migration"
)

type publicDetailCause struct {
	err     error
	message string
}

func (e *publicDetailCause) Error() string { return e.err.Error() }
func (e *publicDetailCause) Unwrap() error { return e.err }
func (e *publicDetailCause) PublicMessage() string {
	return e.message
}

func TestFromErrorMapsDomainSentinels(t *testing.T) {
	cases := []struct {
		err  error
		code string
		exit int
	}{
		{domain.ErrReceiptCorrupt, "MIGRATION_RECEIPT_CORRUPT", 1},
		{domain.ErrStateConflict, "MIGRATION_STATE_CONFLICT", 1},
		{domain.ErrLeaseBusy, "STORAGE_LEASE_BUSY", 1},
		{domain.ErrSourceSecretUnreadable, "SOURCE_SECRET_UNREADABLE", 1},
	}
	for _, tc := range cases {
		public := FromError(tc.err)
		if public.Code != tc.code || public.ExitCode != tc.exit || !errors.Is(public, tc.err) {
			t.Fatalf("mapping %v = %+v", tc.err, public)
		}
	}
}

func TestSchemaUnsupportedUsesIntentionalPublicDetail(t *testing.T) {
	detail := "source NusaMation schema 11 is not supported; this build migrates schema 14 (NusaMation 0.3.x). Update NusaMation to the current release and re-export the offline snapshot. No target data was changed."
	cause := &publicDetailCause{err: domain.ErrSourceSchemaUnsupported, message: detail}
	public := FromError(cause)
	if public.Code != "SOURCE_SCHEMA_UNSUPPORTED" || public.ExitCode != 1 || public.Message != detail || !errors.Is(public, domain.ErrSourceSchemaUnsupported) {
		t.Fatalf("public schema error = %+v", public)
	}
}

func TestPathEscapeUsesIntentionalPublicDetail(t *testing.T) {
	detail := "upload path leaves the declared source root; import from the original NusaMation data directory instead of a copy. No target data was changed."
	cause := &publicDetailCause{err: domain.ErrSourcePathEscape, message: detail}
	public := FromError(cause)
	if public.Code != "SOURCE_PATH_ESCAPE" || public.ExitCode != 1 || public.Message != detail || !errors.Is(public, domain.ErrSourcePathEscape) {
		t.Fatalf("public path escape error = %+v", public)
	}
}

func TestUnknownCauseIsNotRendered(t *testing.T) {
	canary := "bl34-error-canary-never-print"
	public := FromError(errors.New(canary))
	if strings.Contains(public.Error(), canary) {
		t.Fatalf("public error leaked cause: %v", public)
	}
	if public.Cause == nil || !strings.Contains(public.Cause.Error(), canary) {
		t.Fatal("public error lost its internal cause")
	}
}
