// Package node runs the host work of a machine that runs session holders. The controller reaches a host through the
// host's inbox, and the agent answers the work it takes from there. Nothing dials the agent, and it serves no listener.
//
// The package has these parts:
//   - Agent and AgentConfig run the holders, git, file, gate and pane work of one machine. NewAgent checks an AgentConfig.
//   - Answer runs one host-work item from the host's inbox, and Link runs one that needs a connection: an attach, a
//     gate_attach or a gone. The controller queues those items, as the fleethost package's Host does.
//   - Tailnet returns the WhoIs of this machine's tailscaled, and WhoIs names a peer from its remote address. The relay
//     uses both, and ReadSecret and SecretMatches check the fleet secret that each call carries.
//   - HostPanes is the panes of one host. AgentConfig's Panes answers the decline-pane op with it. PaneSnapshot,
//     PaneTransition and PaneEvent are the values it reports.
//   - Load is the load of a host, which enginehost, fleethost and hostload use.
//   - AgentConfig's WakePane answers the wake-pane op.
//
// A session is never relaunched on another host, and internal/node never imports internal/enginehost.
package node
