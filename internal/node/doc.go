// Package node serves node.v2 on a machine that runs session holders. The protocol is spoken over the tailnet: a peer
// sends one Request line, and the agent answers with one Response line. The attach op then turns the connection into a
// byte splice onto the session holder's socket, which carries holder frames unchanged.
//
// The package has these parts:
//   - Version is the protocol version a Request names, and the one an agent serves.
//   - Agent and AgentConfig serve node.v2 on a machine that runs holders. NewAgent checks an AgentConfig, and Serve
//     admits a connection only when WhoIs names its peer and Authorize admits that peer.
//   - Answer runs one host-work item from the host's inbox, and Link runs one that needs a connection: an attach, a
//     gate_attach or a gone. The controller queues those items, as the fleethost package's Host does.
//   - Authorize admits a peer whose WhoIs answer names the controller and its login.
//   - Tailnet returns the WhoIs of this machine's tailscaled, which Serve asks about each peer.
//   - HostPanes is the panes of one host, which an AgentConfig serves through the panes, watch-panes and load
//     ops. Load, PaneSnapshot, PaneTransition and PaneEvent are the values it reports.
//   - AgentConfig's Root and WakePane serve the folders, folder and wake-pane ops, and an agent's refusal of an op is
//     reported as an error that wraps ErrRefused.
//
// A session is never relaunched on another host, and internal/node never imports internal/enginehost.
package node
