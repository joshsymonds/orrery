package fleettransport

// MarshalJSON writes the legacy PascalCase names of the reviewed tool, in the
// order the signed reviewed block has always used. The struct tags name the
// keys for decoding in camel case; decoding folds case, so the accepted keys are
// the same as before. The bytes are exactly the untagged struct's encoding, so
// the signed transcript and the reviewed digest do not change. Each field is
// encoded on its own: the method never marshals ReviewedTool itself.
func (t ReviewedTool) MarshalJSON() ([]byte, error) {
	return jsonObject(
		jsonField{"Entry", t.Entry},
		jsonField{"LockSHA256", t.LockSHA256},
		jsonField{"ClosureSHA256", t.ClosureSHA256},
	)
}

// MarshalJSON writes the legacy PascalCase names of the reviewed permission, in
// the order the signed reviewed block has always used, including zero fields.
// The struct tags are for decoding only; see ReviewedTool.MarshalJSON. Each field
// is encoded on its own, and the nested tool through its own method, so the
// method never marshals ReviewedPermission itself.
func (p ReviewedPermission) MarshalJSON() ([]byte, error) {
	return jsonObject(
		jsonField{"Transfer", p.Transfer},
		jsonField{"Proof", p.Proof},
		jsonField{"Deployment", p.Deployment},
		jsonField{"Tool", p.Tool},
		jsonField{"Candidate", p.Candidate},
		jsonField{"Request", p.Request},
		jsonField{"Attempt", p.Attempt},
		jsonField{"Reporter", p.Reporter},
		jsonField{"Selection", p.Selection},
		jsonField{"Outputs", p.Outputs},
	)
}
