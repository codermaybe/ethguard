package observe

// Combine delivers an independent event to every non-nil sink. A sink panic
// never changes execution or prevents another observer from receiving it.
func Combine(sinks ...Recorder) Recorder {
	active := make([]Recorder, 0, len(sinks))
	for _, sink := range sinks {
		if sink != nil {
			active = append(active, sink)
		}
	}
	if len(active) == 0 {
		return Nop
	}
	return combined(active)
}

type combined []Recorder

func (sinks combined) RecordDecision(event DecisionEvent) {
	for _, sink := range sinks {
		func() {
			defer func() { _ = recover() }()
			copy := event
			copy.Attempts = append([]SourceEvent(nil), event.Attempts...)
			sink.RecordDecision(copy)
		}()
	}
}
