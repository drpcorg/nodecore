//go:build e2e

package grpc_e2e

import (
	"context"
	"testing"
	"time"

	"github.com/drpcorg/nodecore/pkg/chains"
	"github.com/drpcorg/nodecore/test/e2e/internal/harness"
	"github.com/drpcorg/public/pkg/dshackle"
)

// The advertised head is aggregated over every upstream of the chain, but
// label-balancing serves a request from its first group. When the freshest
// head sits outside that group, a `latest` request is answered behind the
// head the instance announced - unless the request switches label-balancing
// off for itself.
func TestGRPCNativeCallLabelBalancingOverrideServesAdvertisedHeadBlackbox(t *testing.T) {
	ctx := context.Background()
	networkName, cleanupNetwork := harness.NewNetwork(t, ctx)
	defer cleanupNetwork()

	nodes := harness.StartHardhatNodes(t, ctx, networkName,
		harness.HardhatNodeSpec{Alias: "hardhat-grpc-override-paid"},
		harness.HardhatNodeSpec{Alias: "hardhat-grpc-override-free"},
	)
	paid, free := nodes[0], nodes[1]
	defer paid.Terminate(ctx)
	defer free.Terminate(ctx)

	// order: [paid], include-default: false - free is outside routing
	nodecore := harness.StartNodecore(t, ctx, networkName, grpcLabelBalancingConfig(paid, free))
	defer nodecore.Terminate(ctx)

	conn, client := harness.GRPCClient(t, nodecore)
	defer conn.Close()
	chain := dshackle.ChainRef(chains.GetChain("ethereum").GrpcId)

	harness.HardhatRPC(t, ctx, free.Endpoint, "hardhat_mine", []any{"0x5"})
	paidHead := hardhatBlockNumber(t, ctx, paid)
	target := hardhatBlockNumber(t, ctx, free)
	if target <= paidHead {
		t.Fatalf("hardhat_mine did not put free ahead of paid: paid=%d free=%d", paidHead, target)
	}
	advertised := waitForAdvertisedHeadAtLeast(t, ctx, client, nodecore, chain, target, 45*time.Second)
	if advertised != target {
		t.Fatalf("advertised head %d is not the head of the free node %d\nlogs:\n%s", advertised, target, nodecore.Logs(ctx))
	}

	latest := harness.NativeCall{
		Chain:   chain,
		ID:      911,
		Method:  "eth_getBlockByNumber",
		Payload: `["latest", false]`,
		Selectors: []*dshackle.Selector{{SelectorType: &dshackle.Selector_HeightSelector{HeightSelector: &dshackle.HeightSelector{
			HeightOrNumber: &dshackle.HeightSelector_Tag{Tag: dshackle.BlockTag_LATEST},
		}}}},
	}

	configured := harness.NativeCallUntilSuccess(t, ctx, client, nodecore, latest, 30*time.Second)
	assertNativeCallBlockNumber(t, configured.GetPayload(), paidHead)

	latest.ID = 912
	latest.ConfigOverrides = &dshackle.ConfigOverrides{LabelBalancing: new(false)}
	overridden, err := harness.NativeCallOnce(ctx, client, latest, 10*time.Second)
	if err != nil {
		t.Fatalf("NativeCall with label_balancing off failed: %v\nlogs:\n%s", err, nodecore.Logs(ctx))
	}
	if !overridden.GetSucceed() {
		t.Fatalf("NativeCall with label_balancing off was rejected: item=%+v error=%s\nlogs:\n%s", overridden, overridden.GetErrorMessage(), nodecore.Logs(ctx))
	}
	assertNativeCallBlockNumber(t, overridden.GetPayload(), advertised)
}
