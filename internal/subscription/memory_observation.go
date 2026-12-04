package subscription

// MemoryObservation and MemoryObserver grant accounting only. They cannot
// reserve local capacity, process work or dispatch a call.
type MemoryObservation interface {
	Retain() func()
	Release()
}
type MemoryObserver interface {
	Active(bytes uint64, incomplete, overflow bool) MemoryObservation
	Resident(bytes uint64, incomplete, overflow bool) MemoryObservation
	Activity() MemoryObservation
}
type MemoryObservationOptions struct {
	Observer                             MemoryObserver
	RecoveryBytes                        uint64
	RecoveryIncomplete, RecoveryOverflow bool
	resident                             MemoryObservation
}

func (o *MemoryObservationOptions) active(bytes uint64, incomplete, overflow bool) MemoryObservation {
	if o == nil || o.Observer == nil {
		return nil
	}
	return o.Observer.Active(bytes, incomplete, overflow)
}
func (o *MemoryObservationOptions) activity() MemoryObservation {
	if o == nil || o.Observer == nil {
		return nil
	}
	return o.Observer.Activity()
}
func releaseObservation(o MemoryObservation) {
	if o != nil {
		o.Release()
	}
}
func retainObservation(o MemoryObservation) func() {
	if o == nil {
		return func() {}
	}
	return o.Retain()
}
func (o *MemoryObservationOptions) residentOwner(bytes uint64, overflow bool) MemoryObservation {
	if o == nil || o.Observer == nil {
		return nil
	}
	if o.resident != nil {
		return o.resident
	}
	return o.Observer.Resident(bytes, overflow, overflow)
}
func observedSum(a, b uint64) (uint64, bool) {
	if b > ^uint64(0)-a {
		return ^uint64(0), true
	}
	return a + b, false
}
func observedProduct(a, b uint64) (uint64, bool) {
	if b != 0 && a > ^uint64(0)/b {
		return ^uint64(0), true
	}
	return a * b, false
}
