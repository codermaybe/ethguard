package client

import (
	"context"

	"github.com/codermaybe/ethguard/internal/client/adapterbridge"
	"github.com/codermaybe/ethguard/internal/runtime"
)

// This fixture exists only in the acceptance overlay, never in production.
type AdapterMemoryPolicyForTest = runtime.CallMemoryPolicy
type AdapterMemoryUsageForTest = runtime.CallMemoryUsage

func OpenAdapterMemoryForTest(cfg Config, policy *AdapterMemoryPolicyForTest) (*Client, error) {
	return openWithCallMemory(cfg, policy)
}

func ReadAdapterMemoryUsageForTest(c *Client) AdapterMemoryUsageForTest {
	return c.runtime.CallMemoryUsage()
}

func AdapterMemoryAmountsForTest(c *Client, declaration adapterbridge.Declaration) (active, resident uint64, err error) {
	entry, output, err := adapterDeclaration(declaration)
	if err != nil {
		return 0, 0, err
	}
	before := c.runtime.CallMemoryUsage()
	reservation, _, err := c.runtime.BeginAdapterCallEntry(context.Background(), entry, declaration.Method, output)
	if err != nil {
		return 0, 0, err
	}
	if reservation == nil {
		return 0, 0, errAdapterOperation
	}
	defer reservation.Release()
	if _, err := reservation.AwaitAdmission(context.Background()); err != nil {
		return 0, 0, err
	}
	after := c.runtime.CallMemoryUsage()
	return after.ReservedBytes - before.ReservedBytes, after.ResidentReservedBytes - before.ResidentReservedBytes, nil
}

func AdapterSubscriptionMemoryAmountsForTest(c *Client, declaration adapterbridge.SubscriptionDeclaration) (active, resident, fixed uint64, err error) {
	kind, valid := subscriptionDeclaration(declaration.Kind)
	if !valid {
		return 0, 0, 0, errAdapterOperation
	}
	before := c.runtime.CallMemoryUsage()
	setup, err := c.runtime.BeginAdapterSubscriptionEntry(context.Background(), kind)
	if err != nil {
		return 0, 0, 0, err
	}
	defer setup.FinishInput()
	if err := setup.Admit(context.Background()); err != nil {
		return 0, 0, 0, err
	}
	defer setup.Stream().Release()
	after := c.runtime.CallMemoryUsage()
	return after.ReservedBytes - before.ReservedBytes, after.ResidentReservedBytes - before.ResidentReservedBytes, setup.Stream().FixedBytes(), nil
}
