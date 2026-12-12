				adapterSubscriptionEventually(t, func() bool {
					status := core.Status()
					m := status.Memory
					if m.ResidentOwners != uint64(len(peers)) || m.Entries != 0 || m.Waiters != 0 || m.ActiveBytes != 0 || m.ActiveWorkItems != 0 || m.EvidenceActiveBytes != 0 {
						return false
					for _, stream := range status.Subscriptions {
						if stream.EndedAt.IsZero() || stream.PendingNative != 0 || stream.PendingDelivery != 0 {
							return false
						}
					}
					return true
				})
				m := core.Status().Memory