	core, err := ethguard.Dial("http://127.0.0.1:1")
	if err != nil {
		t.Fatal(err)
	}
	native := newIndependentBridgeNative()
	auditEntered, auditGate := make(chan struct{}), make(chan struct{})
	allowAudit := sync.OnceFunc(func() { close(auditGate) })
	t.Cleanup(func() { allowAudit(); native.unblockClose(); core.Close() })
	c := New(core, WithAudit(func(_ context.Context, event AuditEvent) {
		if event.Subscription != nil && event.Subscription.Phase == "terminal" {
			close(auditEntered)
			<-auditGate
	}))
	var subscription ethereum.Subscription
	core.ObserveAdapterSubscription(adapterbridge.SubscriptionDeclaration{Kind: adapterbridge.SubscriptionHeads}, func(_ *ethguard.Client, observation adapterbridge.SubscriptionObservation) {
		subscription, err = startChannelObserved(c, t.Context(), "eth_subscribe:newHeads", make(chan int), nil, func(context.Context) (nativeSubscription[int], error) { return native, nil }, func(n int) ([]int, ConversionReport, error) { return []int{n}, ConversionReport{}, nil }, func(int) *SubscriptionAudit { return &SubscriptionAudit{} }, observation)
	if err != nil {
		t.Fatal(err)
	}
	s := subscription.(*channelSubscription[int])
	independentBridgeWait(t, native.nextEntered)
	if u := core.Status().Memory; u.ObservedRoots != 0 || u.ResidentOwners != 1 || u.ResidentBytes != bridgeMemoryLimit {
		t.Fatalf("bridge after setup: %+v", u)
	}
	s.Stop()
	independentBridgeWait(t, native.closeEntered)
	if u := core.Status().Memory; u.ResidentBytes != bridgeMemoryLimit {
		t.Fatalf("Close entry refunded bridge: %+v", u)
	}
	native.unblockClose()
	independentBridgeWait(t, auditEntered)
	if u := core.Status().Memory; u.ResidentBytes != bridgeMemoryLimit {
		t.Fatalf("terminal audit unowned: %+v", u)
	}
	select {
	case <-s.Done():
		t.Fatal("bridge completed before terminal audit")
	default:
	}
	allowAudit()
	independentBridgeWait(t, s.Done())
	if u := core.Status().Memory; u.ResidentOwners != 0 || u.ResidentBytes != 0 || u.ActiveBytes != 0 || u.ObservedRoots != 0 {
		t.Fatalf("bridge tail leaked: %+v", u)
	}