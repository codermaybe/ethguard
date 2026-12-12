			id := fmt.Sprintf("adapterSubscription-%d", p.seq)
			p.subs[id] = conn
			result = adapterSubscriptionJSON(t, id)
	if err := <-sub.Err(); !errors.Is(err, want) {
		t.Fatalf("terminal=%v want=%v", err, want)
	if _, open := <-sub.Err(); open {
		t.Fatal("terminal result channel remains open")
			adapterSubscriptionEventually(t, func() bool { return core.Status().Memory.ResidentOwners == 1 })
			if u := core.Status().Memory; u.ResidentBytes != connection {
				t.Fatalf("resident rejection lost connection R: %+v", u)
	for _, stage := range []string{"head_nil_channel", "logs_shape", "logs_from", "receipts_shape", "cancel"} {
			core, _ := adapterOpen(t, peer.url, adapterTestCapacity, nil, nil)
			observed := 0
			client := ethadapter.New(core, ethadapter.WithAudit(func(_ context.Context, e ethadapter.AuditEvent) {
				observed++
				if e.Subscription.Phase != "setup" || len(e.Subscription.Basis.Members) != 0 || len(e.ConversionReport.Omissions) != 0 || e.AdapterErr == nil || e.CoreErr != nil {
					t.Errorf("preflight classification=%+v", e)
				core.Close() // failed setup must already have detached
			}))
			var sub ethereum.Subscription
			var err error
			switch stage {
			case "head_nil_channel":
				sub, err = client.SubscribeNewHead(t.Context(), nil)
			case "logs_shape":
				sub, err = client.SubscribeFilterLogs(t.Context(), ethereum.FilterQuery{Addresses: make([]common.Address, 40000)}, make(chan types.Log))
			case "logs_from":
				sub, err = client.SubscribeFilterLogs(t.Context(), ethereum.FilterQuery{BlockHash: new(common.Hash), FromBlock: big.NewInt(1)}, make(chan types.Log))
			case "receipts_shape":
				sub, err = client.SubscribeTransactionReceipts(t.Context(), &ethereum.TransactionReceiptsQuery{TransactionHashes: make([]common.Hash, 40000)}, make(chan []*types.Receipt))
			case "cancel":
				ctx, cancel := context.WithCancel(t.Context())
				cancel()
				sub, err = client.SubscribeNewHead(ctx, make(chan *types.Header))
			}
			if sub != nil || err == nil || observed != 1 {
				t.Fatalf("preflight=%v %v observations=%d", sub, err, observed)
			}
			adapterIdle(t, core)
			adapterAwaitConnectionRetirement(t, core)
			select {
			case <-closed:
				t.Fatal("Close passed a blocked subscription observer")
			default:
			if u := core.Status().Memory; u.ResidentBytes < 64<<20 || u.ResidentOwners == 0 {
				t.Fatalf("blocked observer lost bridge R: %+v", u)
			}
				core, client := adapterOpen(t, peer.url, fixed+fast+active+bridge-short, nil, nil)
				var stream ethereum.Subscription
				var err error
				switch kind {
				case adapterbridge.SubscriptionHeads:
					stream, err = client.SubscribeNewHead(t.Context(), nil)
				case adapterbridge.SubscriptionLogs:
					stream, err = client.SubscribeFilterLogs(t.Context(), ethereum.FilterQuery{BlockHash: new(common.Hash), FromBlock: big.NewInt(1)}, make(chan types.Log))
				case adapterbridge.SubscriptionReceipts:
					stream, err = client.SubscribeTransactionReceipts(t.Context(), nil, nil)
				}
				if stream != nil || err == nil {
					t.Fatalf("precondition=%v %v", stream, err)
				}
				if short == 1 && !errors.Is(err, rpc.ErrMemoryBudget) {
					t.Fatalf("setup exact-1 did not reject before From/channel: %v", err)
				}
				if short == 0 {
					if kind == adapterbridge.SubscriptionLogs {
						var conversion *ethadapter.ConversionError
						if !errors.As(err, &conversion) {
							t.Fatalf("exact setup did not reach From: %v", err)
					} else if !errors.Is(err, ethguard.ErrInvalidRequest) {
						t.Fatalf("exact setup did not reach channel check: %v", err)
				}
				adapterIdle(t, core)
				core.Close()
				adapterAwaitConnectionRetirement(t, core)