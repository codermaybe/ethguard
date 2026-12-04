package wss

import "github.com/codermaybe/ethguard/internal/jsonsafe"

// SupportsBoundedSubscriptions declares the WSS dialer's bounded stream support
// without a handshake or capability probe.
func (Dialer) SupportsBoundedSubscriptions() bool { return true }

// Controlled duplex reads require every connection-owned bound explicitly.
// Ordinary zero-value calls retain their previous finite wire defaults.
func (d Dialer) SupportsBoundedReads() bool {
	return d.ReadLimit > 0 && d.ReadLimit <= jsonsafe.MaxBodyBytes && d.MessageTimeout > 0 && d.PendingMessages > 0 && d.PendingBytes > 0
}

func (d Dialer) ConnectionReadLimit() int64 {
	if d.ReadLimit <= 0 {
		return DefaultReadLimit
	}
	return d.ReadLimit
}
