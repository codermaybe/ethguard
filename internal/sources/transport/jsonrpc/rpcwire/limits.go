package rpcwire

import "github.com/codermaybe/ethguard/internal/jsonsafe"

// MaxBodyBytes is the wire codec's audited JSON body ceiling. Keep the shared
// safety limit here so duplex transports depend on their codec boundary.
const MaxBodyBytes = jsonsafe.MaxBodyBytes
