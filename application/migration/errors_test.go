package migration

import (
	"errors"
	"strings"
	"testing"

	domain "github.com/jahrulnr/nusashell/infrastructure/domain/migration"
)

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
