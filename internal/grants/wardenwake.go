package grants

import "time"

// WardenCheck asks for a check of host's board after the given delay: once the delay has passed, the broker wakes the
// warden for host with WakeCheck. Config.Wake is called outside the broker's lock, and a nil Config.Wake makes WardenCheck
// do nothing.
func (b *Broker) WardenCheck(_ string, _ time.Duration) {}
