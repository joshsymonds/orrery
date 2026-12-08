// Package notice defines Key, the key that names what a notice belongs to.
package notice

// Key names the pane, session, epic, alert or limit question's account a notice belongs to. Exactly one of Pane,
// Session, Epic, Alert and Account is set. Host is the orrery name of the pane's host, set with Pane and only with Pane.
// Account is the account key, <account id>@<reset>. A design notice's key sets Design and exactly one of DesignEpic,
// DesignContract, DesignQuestion and DesignStep, and none of the others.
type Key struct {
	Pane           string
	Session        string
	Epic           string
	Alert          string
	Host           string
	Account        string
	Design         string
	DesignEpic     string
	DesignContract string
	DesignQuestion string
	DesignStep     string
}
