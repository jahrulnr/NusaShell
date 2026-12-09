package aggregate

import (
	"errors"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// AccessPolicy is a named, reusable grant set a contact or a group ceiling
// points at (ADR-0015 §2). The four built-ins live in code and are
// read-only; the owner may define more, stored by the repository.
type AccessPolicy struct {
	id    valueobject.PolicyID
	rules valueobject.AccessRules
}

// ID is the policy id.
func (p AccessPolicy) ID() valueobject.PolicyID { return p.id }

// Rules is a snapshot of the grant set; mutating it cannot reach the
// stored policy.
func (p AccessPolicy) Rules() valueobject.AccessRules { return p.rules.Clone() }

// NewAccessPolicy builds an owner-defined policy. Built-in ids are
// read-only and rejected here.
func NewAccessPolicy(id valueobject.PolicyID, rules valueobject.AccessRules) (AccessPolicy, error) {
	if _, ok := valueobject.ParseContactPolicy(id.String()); !ok {
		return AccessPolicy{}, errors.New("invalid access policy id")
	}
	if _, ok := BuiltinAccessPolicy(id); ok {
		return AccessPolicy{}, errors.New("built-in access policies are read-only")
	}
	if err := rules.Validate(id); err != nil {
		return AccessPolicy{}, err
	}
	if rules.MemoryScope == "" {
		rules.MemoryScope = valueobject.MemoryScopeNone
	}
	return AccessPolicy{id: id, rules: rules.Clone()}, nil
}

// BuiltinAccessPolicy answers the four built-in policies; any other id is
// not built in.
func BuiltinAccessPolicy(id valueobject.PolicyID) (AccessPolicy, bool) {
	rules := valueobject.AccessRules{MemoryScope: valueobject.MemoryScopeNone}
	switch id {
	case valueobject.ContactPolicyOwner:
		rules = valueobject.AccessRules{
			Tools: []valueobject.AccessCategory{
				valueobject.AccessReadWorkspace,
				valueobject.AccessWriteWorkspace,
				valueobject.AccessExec,
				valueobject.AccessNetwork,
				valueobject.AccessSendFiles,
				valueobject.AccessBrowser,
				valueobject.AccessMemory,
			},
			MCPServers:  []string{"*"},
			Folders:     []string{"*"},
			Projects:    []string{"*"},
			Runtimes:    []enum.Runtime{enum.RuntimeHarness, enum.RuntimeAgent, enum.RuntimeStudio},
			MemoryScope: valueobject.MemoryScopeOwner,
		}
	case valueobject.ContactPolicyTrusted:
		rules.Runtimes = []enum.Runtime{enum.RuntimeHarness, enum.RuntimeAgent}
		rules.Guard = valueobject.GuardRules{GuardCheckpoints: valueobject.AllGuardCheckpoints}
	case valueobject.ContactPolicyGuest:
		rules.Runtimes = []enum.Runtime{enum.RuntimeHarness}
		rules.Guard = valueobject.GuardRules{GuardCheckpoints: valueobject.AllGuardCheckpoints}
	case valueobject.ContactPolicyBlocked:
		rules.Guard = valueobject.GuardRules{GuardCheckpoints: valueobject.AllGuardCheckpoints}
	default:
		return AccessPolicy{}, false
	}
	return AccessPolicy{id: id, rules: rules}, true
}
