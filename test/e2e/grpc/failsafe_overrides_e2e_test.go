//go:build e2e

package grpc_e2e

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/drpcorg/nodecore/pkg/chains"
	"github.com/drpcorg/nodecore/test/e2e/internal/harness"
	"github.com/drpcorg/public/pkg/dshackle"
)

// The first group's only upstream answers eth_getTransactionCount with a
// retryable error. As configured, the upstream is asked twice (its own retry)
// and the flow retry then moves the request to the next group, which answers.
// The failsafe overrides take those steps away one by one, and the request
// logs of the two nodes show which sends were made.
func TestGRPCNativeCallFailsafeOverridesBlackbox(t *testing.T) {
	ctx := context.Background()
	networkName, cleanupNetwork := harness.NewNetwork(t, ctx)
	defer cleanupNetwork()

	nodes := harness.StartHardhatNodes(t, ctx, networkName,
		harness.HardhatNodeSpec{
			Alias:   "hardhat-grpc-failsafe-paid",
			SeedTxs: 1,
			Rules:   `[{"method":"eth_getTransactionCount","error":{"code":-32000,"message":"request timed out"}}]`,
		},
		harness.HardhatNodeSpec{Alias: "hardhat-grpc-failsafe-free", SeedTxs: 6},
	)
	paid, free := nodes[0], nodes[1]
	defer paid.Terminate(ctx)
	defer free.Terminate(ctx)

	nodecore := harness.StartNodecore(t, ctx, networkName, grpcFailsafeConfig(paid, free))
	defer nodecore.Terminate(ctx)

	conn, client := harness.GRPCClient(t, nodecore)
	defer conn.Close()

	nonce := harness.NativeCall{
		Chain:   dshackle.ChainRef(chains.GetChain("ethereum").GrpcId),
		ID:      920,
		Method:  "eth_getTransactionCount",
		Payload: fmt.Sprintf(`["%s","latest"]`, hardhatAccount),
	}
	// A configured call succeeds through free alone while paid is not serving
	// yet: label-balancing skips a group that has no available upstream. Call
	// until paid has been asked as well, so every counted call below starts
	// there. The log is cleared first: it also holds the nonce read of the
	// harness itself.
	harness.ClearHardhatRequests(t, ctx, paid)
	paidDeadline := time.Now().Add(60 * time.Second)
	for {
		harness.NativeCallUntilSuccess(t, ctx, client, nodecore, nonce, 60*time.Second)
		if harness.CountHardhatRequests(t, ctx, paid, "eth_getTransactionCount") > 0 {
			break
		}
		if time.Now().After(paidDeadline) {
			t.Fatalf("the paid upstream was never asked for eth_getTransactionCount\nlogs:\n%s", nodecore.Logs(ctx))
		}
		time.Sleep(200 * time.Millisecond)
	}

	tests := []struct {
		name      string
		failsafe  *dshackle.FailsafeOverrides
		succeeds  bool
		paidSends int
		freeSends int
	}{
		{name: "as_configured", failsafe: nil, succeeds: true, paidSends: 2, freeSends: 1},
		{name: "retry_off", failsafe: &dshackle.FailsafeOverrides{Retry: new(false)}, succeeds: false, paidSends: 2, freeSends: 0},
		{name: "upstream_retry_off", failsafe: &dshackle.FailsafeOverrides{UpstreamRetry: new(false)}, succeeds: true, paidSends: 1, freeSends: 1},
		{
			name:      "both_retries_off",
			failsafe:  &dshackle.FailsafeOverrides{Retry: new(false), UpstreamRetry: new(false)},
			succeeds:  false,
			paidSends: 1,
			freeSends: 0,
		},
	}

	for i, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			call := nonce
			call.ID = nonce.ID + uint32(i) + 1
			if test.failsafe != nil {
				call.ConfigOverrides = &dshackle.ConfigOverrides{Failsafe: test.failsafe}
			}
			harness.ClearHardhatRequests(t, ctx, paid)
			harness.ClearHardhatRequests(t, ctx, free)

			item, err := harness.NativeCallOnce(ctx, client, call, 10*time.Second)
			if err != nil {
				t.Fatalf("NativeCall failed: %v\nlogs:\n%s", err, nodecore.Logs(ctx))
			}

			if test.succeeds {
				if !item.GetSucceed() {
					t.Fatalf("NativeCall was rejected: item=%+v error=%s\nlogs:\n%s", item, item.GetErrorMessage(), nodecore.Logs(ctx))
				}
				if got := decodeJSONRPCStringResult(t, item.GetPayload()); got != free.NonceHex {
					t.Fatalf("NativeCall was not answered by the free node: got %s want %s item=%+v\nlogs:\n%s", got, free.NonceHex, item, nodecore.Logs(ctx))
				}
			} else {
				if item.GetSucceed() {
					t.Fatalf("NativeCall succeeded with the flow retry off: item=%+v\nlogs:\n%s", item, nodecore.Logs(ctx))
				}
				if !strings.Contains(item.GetErrorMessage(), "request timed out") {
					t.Fatalf("NativeCall did not return the error of the paid node: %q\nlogs:\n%s", item.GetErrorMessage(), nodecore.Logs(ctx))
				}
			}

			paidSends := harness.CountHardhatRequests(t, ctx, paid, "eth_getTransactionCount")
			freeSends := harness.CountHardhatRequests(t, ctx, free, "eth_getTransactionCount")
			if paidSends != test.paidSends || freeSends != test.freeSends {
				t.Fatalf("eth_getTransactionCount sends paid/free: got %d/%d want %d/%d\nlogs:\n%s", paidSends, freeSends, test.paidSends, test.freeSends, nodecore.Logs(ctx))
			}
		})
	}
}

// grpcFailsafeConfig routes paid first and free second, with a flow-level
// retry and a retry of its own on the paid upstream.
func grpcFailsafeConfig(paid, free *harness.RPCNode) string {
	out := `server:
  port: 8080
  grpc-port: 9090
  metrics-port: 0
  pprof-port: 0
  health-port: 9091
  grpc-auth:
    enabled: false
upstream-config:
  mode: default
  failsafe-config:
    retry:
      attempts: 2
      delay: 50ms
  label-balancing:
    order: [paid, free]
  chain-defaults:
    ethereum:
      dispatch:
        broadcast: false
        maximum-value: false
        not-null: false
  score-policy-config:
    calculation-interval: 500ms
  upstreams:
`
	out += grpcFailsafeUpstream(paid, "paid", `      failsafe-config:
        retry:
          attempts: 2
          delay: 50ms
`)
	out += grpcFailsafeUpstream(free, "free", "")
	return out
}

func grpcFailsafeUpstream(upstream *harness.RPCNode, label, failsafeConfig string) string {
	return fmt.Sprintf(`    - id: %s
      chain: ethereum
      group-labels: [%s]
      poll-interval: 1s
%s      connectors:
        - type: json-rpc
          url: %q
      options:
        internal-timeout: 5s
        validation-interval: 30s
        disable-lower-bounds-detection: true
        disable-labels-detection: true
        validate-syncing: false
        validate-peers: false
`, upstream.Alias, label, failsafeConfig, upstream.InternalURL())
}
