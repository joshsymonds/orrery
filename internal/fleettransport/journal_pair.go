package fleettransport

// JournalPair is the controller's journal pair of a reviewed final plan: the
// selection and approval digest, plus the exact reviewed permission and its
// revision. Its commitment is saved in receipts as a digest, so its bytes are
// fixed by Commitment.
type JournalPair struct {
	Selection        FixedSelection
	ApprovalDigest   string
	Reviewed         *ReviewedPermission
	ReviewedRevision string
}

// Commitment returns the canonical bytes of the pair, with the legacy PascalCase
// names in the order the saved commitment has always used. The caller clears any
// live observation state it does not treat as approval identity before the call.
func (p JournalPair) Commitment() ([]byte, error) {
	return jsonObject(
		jsonField{"Selection", p.Selection},
		jsonField{"ApprovalDigest", p.ApprovalDigest},
		jsonField{"Reviewed", p.Reviewed},
		jsonField{"ReviewedRevision", p.ReviewedRevision},
	)
}
