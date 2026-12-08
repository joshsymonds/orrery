// Package clientinbox is the client inbox: the alerts, message receipts and acks that the web pages and the Android app
// take from orrery and give it, through the Devices and Inbox services of proto/orrery/v1/inbox.proto. This package
// holds the interfaces and handler parts of the inbox, which the contracts that build it fill in. Until they do, it
// carries no behavior, and no handler is mounted.
package clientinbox
