// Package clientinbox is the client inbox: the alerts, message receipts and acks that the web pages and the Android app
// take from orrery and give it, through the Devices and Inbox services of proto/orrery/v1/inbox.proto. This package
// holds the inbox's device registry, its queue of items for each device, and the handlers of both services.
package clientinbox
