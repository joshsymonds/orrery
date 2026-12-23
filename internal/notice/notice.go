// Package notice defines Key, the key that names what a notice belongs to.
package notice

// Key names the pane, session, alert or limit question's account a notice belongs to. Exactly one of Pane, Session,
// Alert and Account is set. Host is the orrery name of the pane's host, set with Pane and only with Pane. Account is
// the account key, <account id>@<reset>.
type Key struct {
	Pane    string
	Session string
	Alert   string
	Host    string
	Account string
}
