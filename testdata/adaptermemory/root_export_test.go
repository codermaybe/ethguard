package ethguard

import (
	"github.com/codermaybe/ethguard/internal/client"
	"github.com/codermaybe/ethguard/internal/client/adapterbridge"
)

// This fixture is overlaid as root export_test.go for real adapter acceptance.
type AdapterMemoryPolicy = client.AdapterMemoryPolicyForTest
type AdapterMemoryUsage = client.AdapterMemoryUsageForTest

func OpenAdapterMemoryForTest(cfg Config, policy *AdapterMemoryPolicy) (*Client, error) {
	return wrapClient(client.OpenAdapterMemoryForTest(cfg, policy))
}

func AdapterMemoryUsageForTest(c *Client) AdapterMemoryUsage {
	return client.ReadAdapterMemoryUsageForTest(c.impl)
}

func AdapterMemoryAmountsForTest(c *Client, declaration adapterbridge.Declaration) (active, resident uint64, err error) {
	return client.AdapterMemoryAmountsForTest(c.impl, declaration)
}

func AdapterSubscriptionMemoryAmountsForTest(c *Client, declaration adapterbridge.SubscriptionDeclaration) (active, resident, fixed uint64, err error) {
	return client.AdapterSubscriptionMemoryAmountsForTest(c.impl, declaration)
}
