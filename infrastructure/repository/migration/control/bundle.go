package control

import "github.com/jahrulnr/nusashell/infrastructure/domain/migration"

// ValidateBundle maps storage DTOs to domain semantics and proves receipt,
// ID-map, and ledger consistency without performing recovery or writes.
func ValidateBundle(receipt Receipt, idMap IDMap, ledger []LedgerEntry) error {
	return migration.ValidateBundle(DomainReceipt(receipt), DomainIDMap(idMap), DomainLedger(ledger))
}
