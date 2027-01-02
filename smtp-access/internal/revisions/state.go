package revisions

import (
	"maps"
	"slices"
)

// State is the part of the model ServerReport of contracts/server-reports.tsp that this package knows.
type State struct {
	Current Number            `json:"current,omitempty"`
	Refused []RefusedRevision `json:"refused"`
	Removed []Number          `json:"removed"`
}

// RefusedRevision names a revision that this server does not use.
type RefusedRevision struct {
	Revision Number `json:"revision"`
	Reason   Reason `json:"reason"`
}

// State gives everything from one moment.
func (r *Revisions) State() State {
	r.mutex.RLock()
	defer r.mutex.RUnlock()
	state := State{Current: r.active, Refused: []RefusedRevision{}, Removed: []Number{}}
	for _, number := range slices.Sorted(maps.Keys(r.refused)) {
		state.Refused = append(state.Refused, RefusedRevision{number, r.refused[number]})
	}
	for number := range r.marked {
		// While one of them is in use or on the disk, a restart could bring back the values of any of them.
		if number == r.active || r.files[number] {
			state.Removed = []Number{}
			return state
		}
		state.Removed = append(state.Removed, number)
	}
	slices.Sort(state.Removed)
	return state
}
