// Package alertinbox is the owner's alert inbox. Every notice the router sends becomes one alert in the owner's inbox,
// queued to each device. Each device acknowledges an alert delivered and seen, a seen on one device clears the alert on
// all of them, and the phone is pushed at most once for it.
package alertinbox
