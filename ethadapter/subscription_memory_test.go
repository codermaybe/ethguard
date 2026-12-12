			stream := &subscriptionRecordingStream{}
			fixed, err := stream.Reserve(stream.FixedBytes())
			if err != nil {
				t.Fatal(err)
			}
			s := newChannelSubscription[int]()
			_, s.delivery = bridge.WithSetup(t.Context(), s)
			native := newIndependentBridgeNative()
			native.unblockClose()
			entered, gate, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
			release := sync.OnceFunc(func() { close(gate) })
			t.Cleanup(release)
			block := func() { close(entered); <-gate }
			client := &Client{audit: func(_ context.Context, e AuditEvent) {
				if stream.processing.Load() != 0 {
					t.Error("user observer ran while D was held")
				if e.Subscription.Phase == stage {
					block()
			}}
			flow := &subscriptionFlow[int, int]{client: client, sub: s, native: native, basis: native.Basis(), stream: stream, fixed: fixed, controlled: true, observationCtx: t.Context(), setupCtx: t.Context(), method: "test", started: time.Now(), channel: make(chan int, 1), convert: func(value int) ([]int, ConversionReport, error) {
				if stream.processing.Load() != 1 {
					t.Error("To ran without its D")
				if stage == "conversion" {
					block()
				return []int{value}, ConversionReport{}, nil
			}, audit: func(int) *SubscriptionAudit { return &SubscriptionAudit{} }}
			flow.setupObserved = client.prepareSubscriptionObservation("test", &SubscriptionAudit{Phase: "setup"}, ConversionReport{}, nil, nil)
			go func() { flow.runControlled(adapterbridge.SubscriptionOutcome{Committed: true}); close(done) }()
			independentBridgeWait(t, native.nextEntered)
			native.events <- 1
			if stage == "terminal" {
				independentBridgeWait(t, native.nextEntered)
				s.Stop()
			}
			independentBridgeWait(t, entered)
			s.Stop()
			used, live, _ := stream.snapshot()
			if used < stream.FixedBytes() || live < 1 {
				t.Fatalf("blocked %s lost fixed reservation", stage)
			}
			if stage != "terminal" && live < 3 {
				t.Fatalf("blocked %s lost native/converted ownership: %d", stage, live)
			}
			select {
			case <-done:
				t.Fatal("coordinator exited before blocked processing/observer")
			default:
			}
			select {
			case <-s.Done():
				t.Fatal("Complete preceded owner refund")
			default:
			}
			release()
			independentBridgeWait(t, done)
			if used, live, _ := stream.snapshot(); used != 0 || live != 0 {
				t.Fatalf("settled pipeline retained %d/%d", used, live)
			}
			if native.leases.Load() != 0 {
				t.Fatal("source lease retained")
			}
			s.Complete()
			independentBridgeWait(t, s.Done())
	stream := &subscriptionRecordingStream{}
	fixed, err := stream.Reserve(stream.FixedBytes())
	if err != nil {
		t.Fatal(err)
	}
	s := newChannelSubscription[int]()
	_, s.delivery = bridge.WithSetup(t.Context(), s)
	native := newIndependentBridgeNative()
	native.unblockClose()
	entered, gate, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(gate) })
	t.Cleanup(release)
	flow := &subscriptionFlow[int, int]{client: &Client{}, sub: s, native: native, basis: native.Basis(), stream: stream, fixed: fixed, controlled: true, channel: make(chan int), convert: func(value int) ([]int, ConversionReport, error) {
		if value == 4 {
			close(entered)
			<-gate
		return []int{value}, ConversionReport{}, nil
	}, audit: func(int) *SubscriptionAudit { return &SubscriptionAudit{} }}
	go func() { flow.runControlled(adapterbridge.SubscriptionOutcome{Committed: true}); close(done) }()
	independentBridgeWait(t, native.nextEntered)
	native.events <- 1
	independentBridgeWait(t, native.nextEntered)
	independentBridgeEventually(t, func() bool { return len(s.queue) == 0 })
	for value := 2; value <= 3; value++ {
		native.events <- value
	}
	if len(s.queue) != 2 {
		t.Fatal("FIFO is not holding its two converted events")
	}
	native.events <- 4
	independentBridgeWait(t, entered)
	amount, err := subscriptionConversionBytes(1024)
	if err != nil {
		t.Fatal(err)
	}
	used, live, peak := stream.snapshot()
	if live != 6 || peak != 6 || used != stream.FixedBytes()+1024+4*amount {
		t.Fatalf("six physical roles missing: used=%d live=%d peak=%d", used, live, peak)
	}
	s.Stop()
	release()
	independentBridgeWait(t, done)
	if used, live, _ := stream.snapshot(); used != 0 || live != 0 {
		t.Fatalf("stop retained sender/FIFO/converter: %d/%d", used, live)
	}
	s.Complete()
	amount, err := subscriptionConversionBytes(1024)
	if err != nil {
		t.Fatal(err)
	}
	stream := &subscriptionRecordingStream{limit: (64 << 10) + 1024 + amount - 1}
	fixed, err := stream.Reserve(stream.FixedBytes())
	if err != nil {
		t.Fatal(err)
	}
	s := newChannelSubscription[int]()
	_, s.delivery = bridge.WithSetup(t.Context(), s)
	native := newIndependentBridgeNative()
	native.unblockClose()
	var events atomic.Int32
	client := &Client{audit: func(_ context.Context, e AuditEvent) {
		if e.Subscription.Phase == "event" {
			events.Add(1)
			if stream.processing.Load() != 0 || !errors.Is(e.AdapterErr, ethguard.ErrHeadMemoryBudget) {
				t.Errorf("refusal observation=%+v", e)
			if _, live, _ := stream.snapshot(); live != 2 {
				t.Errorf("refusal lost incoming/fixed: %d", live)
	}}
	flow := &subscriptionFlow[int, int]{client: client, sub: s, native: native, basis: native.Basis(), stream: stream, fixed: fixed, controlled: true, observationCtx: t.Context(), setupCtx: t.Context(), channel: make(chan int), convert: func(int) ([]int, ConversionReport, error) {
		t.Error("To ran before converted reservation")
		return nil, ConversionReport{}, nil
	}, audit: func(int) *SubscriptionAudit {
		if stream.processing.Load() != 1 {
			t.Error("refusal preparation lacked incoming D")
		return &SubscriptionAudit{}
	}}
	flow.setupObserved = client.prepareSubscriptionObservation("test", &SubscriptionAudit{Phase: "setup"}, ConversionReport{}, nil, nil)
	done := make(chan struct{})
	go func() { flow.runControlled(adapterbridge.SubscriptionOutcome{Committed: true}); close(done) }()
	independentBridgeWait(t, native.nextEntered)
	native.events <- 1
	independentBridgeWait(t, done)
	if events.Load() != 1 {
		t.Fatal("refusal event not observed")
	}
	if used, live, _ := stream.snapshot(); used != 0 || live != 0 {
		t.Fatalf("refusal leaked %d/%d", used, live)
	}
	if got := <-s.Err(); !errors.Is(got, ethguard.ErrHeadMemoryBudget) {
		t.Fatalf("refusal terminal=%v", got)
	}
	s.Complete()