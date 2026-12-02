package interpret

import (
	"slices"
)

// Wake records that the epics named by epics changed, so the next pass Run makes passes them. Any goroutine may call it,
// it never blocks, and it takes only the runner's own mutex.
func (r *Runner) Wake(epics []string) {
	r.mu.Lock()
	r.wakeLocked(epics)
	r.mu.Unlock()
	select {
	case r.signal <- struct{}{}:
	default:
	}
}

// wakeLocked adds each of epics to the woken set. The caller holds r.mu.
func (r *Runner) wakeLocked(epics []string) {
	for _, epic := range epics {
		r.woken[epic] = struct{}{}
	}
}

// takeWoken returns the woken epics, sorted, and removes them from the woken set, except the epics whose drive is under
// way: the pass does not decide those, so their wakes stay until the drive ends (see endDrive).
func (r *Runner) takeWoken() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var epics []string
	for epic := range r.woken {
		if _, driving := r.drives[epic]; driving {
			continue
		}
		epics = append(epics, epic)
		delete(r.woken, epic)
	}
	slices.Sort(epics)
	return epics
}
