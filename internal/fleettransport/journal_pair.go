package fleettransport

// JournalPair is the controller's journal pair of a reviewed final plan: the
// selection and approval digest, plus the exact reviewed permission and its
// revision. Its commitment is saved in receipts as a digest, so its bytes are
// fixed. The struct tags name the keys in camel case for the linters only:
// nothing decodes a JournalPair.
type JournalPair struct {
	Selection        FixedSelection      `json:"selection"`
	ApprovalDigest   string              `json:"approvalDigest"`
	Reviewed         *ReviewedPermission `json:"reviewed"`
	ReviewedRevision string              `json:"reviewedRevision"`
}

// MarshalJSON writes the legacy PascalCase names of the journal pair, in the
// order the saved commitment has always used. Each field is encoded on its own,
// so the method never marshals JournalPair itself.
func (p JournalPair) MarshalJSON() ([]byte, error) {
	return jsonObject(
		jsonField{"Selection", p.Selection},
		jsonField{"ApprovalDigest", p.ApprovalDigest},
		jsonField{"Reviewed", p.Reviewed},
		jsonField{"ReviewedRevision", p.ReviewedRevision},
	)
}

// Commitment returns the canonical bytes of the pair. The caller clears any live
// observation state it does not treat as approval identity before the call.
func (p JournalPair) Commitment() ([]byte, error) {
	return encodeCommitment(p)
}
