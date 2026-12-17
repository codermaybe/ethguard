package ethguard_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"testing"
	"time"

	"github.com/codermaybe/ethguard"
	"github.com/codermaybe/ethguard/config"
	"github.com/codermaybe/ethguard/ethadapter"
	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/ethereum/go-ethereum"
)

func callSafetyPublicClient(t *testing.T, bodies []string) (*ethguard.Client, []*sourceWirePeer) {
	t.Helper()
	cfg := ethguard.Config{ChainID: 1}
	peers := make([]*sourceWirePeer, len(bodies))
	for i, body := range bodies {
		peers[i] = newSourceWirePeer(t, false, func(req sourceWireRequest) string {
			if req.Method == methods.MethodCall {
				return body
			}
			if result := referenceWire(req); result != "" {
				return result
			}
			return `"result":"0x1"`
		})
		cfg.Upstreams = append(cfg.Upstreams, config.Upstream{ID: fmt.Sprintf("call-source-%d", i), Endpoint: peers[i].endpoint})
	}
	client, err := ethguard.Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	return client, peers
}

func callSafetyPublicBasis(t *testing.T, decision *rpc.Decision) {
	t.Helper()
	if decision == nil || decision.Adjudication.Basis != 3 || decision.Adjudication.Required != 2 {
		t.Fatalf("changed fixed N/Q: %+v", decision)
	}
	for _, source := range decision.Support {
		if source.Name == "call-source-0" {
			t.Fatalf("malformed source contributed support: %+v", decision)
		}
	}
	if decision.Extensions != nil {
		for _, field := range decision.Extensions.Fields {
			for _, source := range field.Sources {
				if source.Name == "call-source-0" {
					t.Fatalf("malformed source contributed extension: %+v", field)
				}
			}
		}
	}
}

func TestCallSafetyPublicThreeSourceAdmission(t *testing.T) {
	const illegalResult = `"result":{"code":3,"message":"execution reverted","data":"0x1111","Data":"0xdeadbeef","badOnly":true}`
	const missingRevert = `"error":{"code":3,"message":"execution reverted"}`
	const legalRevert = `"error":{"code":3,"message":"execution reverted","data":"0xdead"}`
	const success = `"result":"0xbeef"`
	for _, tc := range []struct {
		name      string
		bodies    [3]string
		wantError error
		wantValue string
		wantData  []byte
		revert    bool
	}{
		{name: "object result cannot join error", bodies: [3]string{illegalResult, missingRevert, success}, wantError: ethguard.ErrConflict},
		{name: "withheld alias cannot leak", bodies: [3]string{illegalResult, missingRevert, ""}, wantError: ethguard.ErrInsufficientSupport},
		{name: "unsafe error cannot join error", bodies: [3]string{`"error":{"code":3,"message":"execution reverted","data":{"reason":1,"reas\u006fn":2}}`, missingRevert, success}, wantError: ethguard.ErrConflict},
		{name: "legal successful majority", bodies: [3]string{illegalResult, success, success}, wantValue: `"0xbeef"`, wantData: []byte{0xbe, 0xef}},
		{name: "legal revert majority", bodies: [3]string{illegalResult, legalRevert, legalRevert}, wantValue: `{"data":"0xdead"}`, wantData: []byte{0xde, 0xad}, revert: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, _ := callSafetyPublicClient(t, tc.bodies[:])
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			decision, err := callDecision(client.Call(ctx, methods.MethodCall, map[string]any{}, "0x10"))
			callSafetyPublicBasis(t, &decision)
			if tc.wantError != nil {
				if !errors.Is(err, tc.wantError) || decision.Status != rpc.Unknown {
					t.Fatalf("raw false quorum: status=%s value=%s err=%v", decision.Status, decision.Value, err)
				}
			} else if err != nil || decision.Status != rpc.Corroborated || string(decision.Value) != tc.wantValue || len(decision.Support) != 2 {
				t.Fatalf("raw majority lost: status=%s value=%s err=%v", decision.Status, decision.Value, err)
			}

			data, result, err := client.CallContract(ctx, ethapi.CallMsg{}, big.NewInt(16))
			callSafetyPublicBasis(t, result.Decision)
			var revert *ethguard.RevertError
			if tc.wantError != nil {
				if !errors.Is(err, tc.wantError) || errors.As(err, &revert) || data != nil || result.Decision.Status != rpc.Unknown {
					t.Fatalf("typed false revert: data=%x decision=%+v err=%v", data, result.Decision, err)
				}
			} else if tc.revert {
				if !errors.As(err, &revert) || data != nil || !bytes.Equal(revert.Data, tc.wantData) || string(revert.DataRaw) != `"0xdead"` {
					t.Fatalf("typed revert majority lost: data=%x revert=%+v err=%v", data, revert, err)
				}
			} else if err != nil || !bytes.Equal(data, tc.wantData) {
				t.Fatalf("typed successful majority lost: data=%x err=%v", data, err)
			}

			data, err = ethadapter.New(client).CallContract(ctx, ethereum.CallMsg{}, big.NewInt(16))
			revert = nil
			switch {
			case tc.wantError != nil:
				if !errors.Is(err, tc.wantError) || errors.As(err, &revert) || data != nil {
					t.Fatalf("adapter false revert: data=%x err=%v", data, err)
				}
			case tc.revert:
				if !errors.As(err, &revert) || data != nil || !bytes.Equal(revert.Data, tc.wantData) || string(revert.DataRaw) != `"0xdead"` {
					t.Fatalf("adapter revert majority lost: data=%x revert=%+v err=%v", data, revert, err)
				}
			default:
				if err != nil || !bytes.Equal(data, tc.wantData) {
					t.Fatalf("adapter successful majority lost: data=%x err=%v", data, err)
				}
			}
		})
	}
}

func TestCallSafetyPublicForwardedAndPending(t *testing.T) {
	for _, route := range []struct {
		name   string
		count  int
		block  string
		status rpc.Status
	}{
		{name: "forwarded", count: 1, block: "0x10", status: rpc.Forwarded},
		{name: "pending", count: 3, block: "pending", status: rpc.Selected},
	} {
		t.Run(route.name, func(t *testing.T) {
			for _, tc := range []struct {
				name      string
				body      string
				wantValue string
				wantRaw   string
				wantData  []byte
				wantError error
			}{
				{name: "legal revert", body: `"error":{"code":3,"message":"execution reverted: selected","data":"0XDeAd"}`, wantValue: `{"code":3,"message":"execution reverted: selected","data":"0XDeAd"}`, wantRaw: `"0XDeAd"`, wantData: []byte{0xde, 0xad}},
				{name: "lowercase revert", body: `"error":{"code":3,"message":"execution reverted: selected","data":"0xdead"}`, wantValue: `{"code":3,"message":"execution reverted: selected","data":"0xdead"}`, wantRaw: `"0xdead"`, wantData: []byte{0xde, 0xad}},
				{name: "empty revert", body: `"error":{"code":3,"message":"execution reverted: selected","data":"0x"}`, wantValue: `{"code":3,"message":"execution reverted: selected","data":"0x"}`, wantRaw: `"0x"`, wantData: []byte{}},
				{name: "uppercase empty revert", body: `"error":{"code":3,"message":"execution reverted: selected","data":"0X"}`, wantValue: `{"code":3,"message":"execution reverted: selected","data":"0X"}`, wantRaw: `"0X"`, wantData: []byte{}},
				{name: "null revert data", body: `"error":{"code":3,"message":"execution reverted: selected","data":null}`, wantValue: `{"code":3,"message":"execution reverted: selected","data":null}`, wantRaw: `null`},
				{name: "odd revert data", body: `"error":{"code":3,"message":"execution reverted: selected","data":"0x0"}`, wantValue: `{"code":3,"message":"execution reverted: selected","data":"0x0"}`, wantRaw: `"0x0"`},
				{name: "invalid revert data", body: `"error":{"code":3,"message":"execution reverted: selected","data":"0xzz"}`, wantValue: `{"code":3,"message":"execution reverted: selected","data":"0xzz"}`, wantRaw: `"0xzz"`},
				{name: "outer error duplicate stays last wins", body: `"error":{"code":3,"message":"execution reverted: selected","data":{"ignored":true},"data":"0XDeAd"}`, wantValue: `{"code":3,"message":"execution reverted: selected","data":"0XDeAd"}`, wantRaw: `"0XDeAd"`, wantData: []byte{0xde, 0xad}},
				{name: "missing revert data", body: `"error":{"code":3,"message":"execution reverted: selected"}`, wantValue: `{"code":3,"message":"execution reverted: selected"}`},
				{name: "structured revert data", body: `"error":{"code":3,"message":"execution reverted: selected","data":{"reason":"nope"}}`, wantValue: `{"code":3,"message":"execution reverted: selected","data":{"reason":"nope"}}`, wantRaw: `{"reason":"nope"}`},
				{name: "object result rejected", body: `"result":{"code":3,"message":"execution reverted","data":"0x1111","Data":"0xdeadbeef"}`, wantError: ethguard.ErrMalformedResponse},
				{name: "duplicate data rejected", body: `"error":{"code":3,"message":"execution reverted","data":{"reason":1,"reason":2}}`, wantError: ethguard.ErrMalformedResponse},
				{name: "escaped duplicate data rejected", body: `"error":{"code":3,"message":"execution reverted","data":{"reason":1,"reas\u006fn":2}}`, wantError: ethguard.ErrMalformedResponse},
				{name: "deep data rejected", body: `"error":{"code":3,"message":"execution reverted","data":` + strings.Repeat("[", jsonsafe.MaxNestingDepth+1) + "0" + strings.Repeat("]", jsonsafe.MaxNestingDepth+1) + `}`, wantError: ethguard.ErrMalformedResponse},
			} {
				t.Run(tc.name, func(t *testing.T) {
					bodies := make([]string, route.count)
					for i := range bodies {
						bodies[i] = tc.body
					}
					client, peers := callSafetyPublicClient(t, bodies)
					ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
					defer cancel()
					decision, err := callDecision(client.Call(ctx, methods.MethodCall, map[string]any{}, route.block))
					if tc.wantValue == "" {
						if !errors.Is(err, tc.wantError) || decision.Status != rpc.Unknown || len(decision.Support) != 0 {
							t.Fatalf("unsafe raw local answer accepted: status=%s value=%s err=%v", decision.Status, decision.Value, err)
						}
					} else if err != nil || decision.Status != route.status || string(decision.Value) != tc.wantValue {
						t.Fatalf("local error envelope changed: status=%s value=%s context=%+v err=%v", decision.Status, decision.Value, decision.Revert, err)
					}
					var data []byte
					var result ethguard.CallResult
					if route.block == "pending" {
						data, result, err = client.PendingCallContract(ctx, ethapi.CallMsg{})
					} else {
						data, result, err = client.CallContract(ctx, ethapi.CallMsg{}, big.NewInt(16))
					}
					var revert *ethguard.RevertError
					if tc.wantValue == "" {
						if !errors.Is(err, tc.wantError) || errors.As(err, &revert) || data != nil || result.Decision == nil || result.Decision.Status != rpc.Unknown {
							t.Fatalf("unsafe typed local answer accepted: data=%x result=%+v err=%v", data, result, err)
						}
					} else if !errors.As(err, &revert) || data != nil || result.Decision == nil || result.Decision.Status != route.status || !bytes.Equal(revert.Data, tc.wantData) || (revert.Data == nil) != (tc.wantData == nil) || string(revert.DataRaw) != tc.wantRaw || !strings.Contains(err.Error(), "execution reverted: selected") {
						t.Fatalf("typed local revert changed: data=%x revert=%+v result=%+v err=%v", data, revert, result, err)
					}
					if revert != nil {
						got, ok := ethadapter.RevertErrorData(fmt.Errorf("application: %w", err))
						if ok != (tc.wantData != nil) || !bytes.Equal(got, tc.wantData) || (got == nil) != (tc.wantData == nil) {
							t.Fatalf("helper changed native projection: data=%#v ok=%v want=%#v", got, ok, tc.wantData)
						}
						if len(got) > 0 {
							got[0] ^= 0xff
							if !bytes.Equal(revert.Data, tc.wantData) || string(revert.DataRaw) != tc.wantRaw {
								t.Fatal("helper mutation reached native revert")
							}
						}
					}
					if route.block == "pending" {
						for _, peer := range peers {
							if peer.headerRequests.Load() != 0 {
								t.Fatal("pending call established a reference")
							}
						}
					}
				})
			}
		})
	}
}
