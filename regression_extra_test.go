package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
)

// regressionRPC 是只读回归测试用的最小 JSON-RPC 服务；按方法记录调用。
type regressionRPC struct {
	mu         sync.Mutex
	calls      []string
	chainID    string
	gasPrice   string
	callResult string
	sendErr    string
	receipt    any
	nonceHex   string
	codeHex    string
	batchSizes []int
}

func (f *regressionRPC) methods() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func (f *regressionRPC) batches() []int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]int(nil), f.batchSizes...)
}

func (f *regressionRPC) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	type request struct {
		ID     json.RawMessage   `json:"id"`
		Method string            `json:"method"`
		Params []json.RawMessage `json:"params"`
	}
	one := func(req request) map[string]any {
		f.mu.Lock()
		f.calls = append(f.calls, req.Method)
		f.mu.Unlock()
		var result any
		switch req.Method {
		case "eth_chainId":
			result = f.chainID
			if result == "" {
				result = "0x1a3a"
			}
		case "eth_call":
			result = f.callResult
			if result == "" {
				result = "0x" + strings.Repeat("0", 64)
			}
		case "eth_gasPrice":
			result = f.gasPrice
		case "eth_getTransactionReceipt":
			result = f.receipt
		case "eth_getTransactionCount":
			result = f.nonceHex
			if result == "" {
				result = "0x0"
			}
		case "eth_getCode":
			result = f.codeHex
			if result == "" {
				result = "0x"
			}
		case "eth_sendRawTransaction":
			if f.sendErr != "" {
				return map[string]any{"jsonrpc": "2.0", "id": req.ID, "error": map[string]any{"code": -32000, "message": f.sendErr}}
			}
			result = "0x" + strings.Repeat("0", 64)
		default:
			result = nil
		}
		return map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result}
	}
	w.Header().Set("Content-Type", "application/json")
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) > 0 && trimmed[0] == '[' {
		var reqs []request
		if err := json.Unmarshal(trimmed, &reqs); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		f.batchSizes = append(f.batchSizes, len(reqs))
		f.mu.Unlock()
		replies := make([]map[string]any, 0, len(reqs))
		for _, req := range reqs {
			replies = append(replies, one(req))
		}
		_ = json.NewEncoder(w).Encode(replies)
		return
	}
	var req request
	if err := json.Unmarshal(trimmed, &req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	_ = json.NewEncoder(w).Encode(one(req))
}

func TestEnsureMasterUplineNeverBinds(t *testing.T) {
	prev := CurrentGame()
	defer applyGameConfig(prev)
	applyGameConfig(GameConfig{
		Enabled:   true,
		ChainID:   mainnetChainID,
		Arena:     "0x0000000000000000000000000000000000000011",
		Token:     "0x0000000000000000000000000000000000000012",
		Relations: "0x0000000000000000000000000000000000000013",
		UplineOf:  "masterOf(address)",
		GasToken:  defaultGasToken,
	})
	fake := &regressionRPC{}
	server := httptest.NewServer(fake)
	defer server.Close()
	chain := NewChain([]string{server.URL}, mainnetChainID)
	master := common.HexToAddress("0x00000000000000000000000000000000000000aa")

	// 主号没有上级：只提示，不代任何绑定，也不发送交易。
	fake.callResult = "0x" + strings.Repeat("0", 64)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := ensureMasterUpline(ctx, chain, master)
	if err == nil || !strings.Contains(err.Error(), "尚未绑定上级") || !strings.Contains(err.Error(), "不会自动") {
		t.Fatalf("zero upline should only prompt: %v", err)
	}
	for _, m := range fake.methods() {
		if strings.HasPrefix(m, "eth_send") || m == "eth_sign" {
			t.Fatalf("master-upline check must be read-only, saw %s", m)
		}
	}

	// 主号已有上级：读取后返回成功，同样不通写接口。
	up := common.HexToAddress("0x00000000000000000000000000000000000000bb")
	fake.callResult = "0x" + strings.Repeat("0", 24) + strings.TrimPrefix(up.Hex(), "0x")
	if err := ensureMasterUpline(ctx, chain, master); err != nil {
		t.Fatalf("bound master should pass: %v", err)
	}
}

func TestRefreshGasPriceUsesNodePriceWithFloorAndCap(t *testing.T) {
	fake := &regressionRPC{gasPrice: "0x2540be400"} // 10 gwei
	server := httptest.NewServer(fake)
	defer server.Close()
	chain := NewChain([]string{server.URL}, mainnetChainID)
	chain.SetGasPrice(bigWei(12_000_000_000))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	chain.RefreshGasPrice(ctx)
	if got, want := chain.GasPrice(), bigWei(13_000_000_000); got.Cmp(want) != 0 {
		t.Fatalf("gas price=%s, want %s (node 10 gwei * 1.3)", got, want)
	}

	// 用户设定的下限高于节点价时，不应低于下限。
	chain.SetGasPrice(bigWei(20_000_000_000))
	chain.RefreshGasPrice(ctx)
	if got, want := chain.GasPrice(), bigWei(20_000_000_000); got.Cmp(want) != 0 {
		t.Fatalf("gas price=%s, want floor %s", got, want)
	}

	// 异常高的节点报价被封顶。
	chain.SetGasPrice(bigWei(12_000_000_000))
	fake.gasPrice = fmt.Sprintf("0x%x", uint64(5_000_000_000_000))
	chain.RefreshGasPrice(ctx)
	if got, want := chain.GasPrice(), bigWei(5_000_000_000_000); got.Cmp(want) != 0 {
		t.Fatalf("gas price=%s, want cap %s", got, want)
	}
}

func TestSendRejectsTransactionOverGasLimit(t *testing.T) {
	chain := NewChain(nil, mainnetChainID)
	to := common.HexToAddress("0x00000000000000000000000000000000000000cc")
	tx := types.NewTx(&types.LegacyTx{
		Nonce: 0,
		Gas:   maxTransactionGas + 1,
		To:    &to,
	})
	err := chain.Send(context.Background(), tx)
	if !errors.Is(err, errGasCapacity) {
		t.Fatalf("oversize tx error=%v, want errGasCapacity", err)
	}
	if !strings.Contains(err.Error(), "未广播") {
		t.Fatalf("oversize tx must not be broadcast: %v", err)
	}
}

func TestStaticAssetsAreNoStore(t *testing.T) {
	// 只需静态路由，不需要初始化完整 Server 状态。
	s := &Server{token: "test-token"}
	handler := s.Handler()
	for _, path := range []string{"/", "/app.js"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("%s status=%d", path, rr.Code)
		}
		if got := rr.Header().Get("Cache-Control"); got != "no-store" {
			t.Fatalf("%s Cache-Control=%q, want no-store", path, got)
		}
		if got := rr.Header().Get("X-Content-Type-Options"); got != "nosniff" {
			t.Fatalf("%s X-Content-Type-Options=%q", path, got)
		}
		if !strings.Contains(rr.Header().Get("Content-Security-Policy"), "default-src 'self'") {
			t.Fatalf("%s missing CSP", path)
		}
	}
}

func bigWei(n int64) *big.Int {
	return big.NewInt(n)
}

func TestBroadcastFailureReleasesPending(t *testing.T) {
	journalDir := filepath.Join(t.TempDir(), "pending")
	if err := os.MkdirAll(journalDir, 0o700); err != nil {
		t.Fatal(err)
	}
	// 待确认 journal 使用私有写：父目录必须收紧 ACL。
	if err := protectDirectory(journalDir, true); err != nil {
		t.Fatal(err)
	}
	fake := &regressionRPC{sendErr: "insufficient funds for gas * price + value"}
	server := httptest.NewServer(fake)
	defer server.Close()
	chain := NewChain([]string{server.URL}, mainnetChainID)
	chain.journalPath = filepath.Join(journalDir, "keys.json.pending.json")

	key, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	to := common.HexToAddress("0x00000000000000000000000000000000000000dd")
	rawTx := types.NewTx(&types.LegacyTx{
		Nonce: 0, To: &to, Value: big.NewInt(0),
		Gas: 21_000, GasPrice: big.NewInt(12_000_000_000),
	})
	signed, err := types.SignTx(rawTx, types.NewEIP155Signer(big.NewInt(mainnetChainID)), key)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := chain.Send(ctx, signed); err == nil || !strings.Contains(err.Error(), "insufficient funds") {
		t.Fatalf("broadcast should fail with the node rejection, got %v", err)
	}
	p, err := chain.pending()
	if err != nil {
		t.Fatal(err)
	}
	if p == nil || !p.Resolved || p.Outcome != "broadcast-failed" {
		t.Fatalf("broadcast failure must release the pending journal: %+v", p)
	}
}

func TestRecoverPendingChecksReceiptBeforeRebroadcast(t *testing.T) {
	hash := common.HexToHash("0x" + strings.Repeat("ab", 32))
	from := common.HexToAddress("0x00000000000000000000000000000000000000ee")
	for _, tc := range []struct {
		name           string
		withReceipt    bool
		confirmedNonce string
		wantErr        string
		wantOutcome    string
	}{
		{name: "receipt confirms", withReceipt: true, confirmedNonce: "0x5", wantOutcome: "confirmed"},
		{name: "nonce consumed", withReceipt: false, confirmedNonce: "0x6", wantErr: "nonce 已被其他交易消费", wantOutcome: "nonce-consumed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			journalDir := filepath.Join(t.TempDir(), "pending")
			if err := os.MkdirAll(journalDir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := protectDirectory(journalDir, true); err != nil {
				t.Fatal(err)
			}
			journalPath := filepath.Join(journalDir, "keys.json.pending.json")
			p := PendingTransaction{
				ChainID: mainnetChainID,
				Hash:    hash,
				From:    from,
				Nonce:   5,
				Created: time.Now(),
			}
			data, err := json.MarshalIndent(p, "", "  ")
			if err != nil {
				t.Fatal(err)
			}
			if err := atomicPrivateWrite(journalPath, data); err != nil {
				t.Fatal(err)
			}
			fake := &regressionRPC{nonceHex: tc.confirmedNonce}
			if tc.withReceipt {
				fake.receipt = map[string]any{
					"transactionHash":   hash.Hex(),
					"transactionIndex":  "0x0",
					"blockHash":         "0x" + strings.Repeat("00", 32),
					"blockNumber":       "0x1",
					"gasUsed":           "0x5208",
					"cumulativeGasUsed": "0x5208",
					"effectiveGasPrice": "0x2cb417800",
					"contractAddress":   nil,
					"logs":              []any{},
					"logsBloom":         "0x" + strings.Repeat("00", 256),
					"status":            "0x1",
					"type":              "0x0",
				}
			}
			server := httptest.NewServer(fake)
			defer server.Close()
			chain := NewChain([]string{server.URL}, mainnetChainID)
			chain.journalPath = journalPath
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			err = chain.RecoverPending(ctx)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("RecoverPending: %v", err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("RecoverPending error=%v, want %q", err, tc.wantErr)
			}
			got, err := chain.pending()
			if err != nil {
				t.Fatal(err)
			}
			if got == nil || !got.Resolved || got.Outcome != tc.wantOutcome {
				t.Fatalf("pending after recovery=%+v", got)
			}
			for _, m := range fake.methods() {
				if m == "eth_sendRawTransaction" {
					t.Fatal("confirmed or consumed nonce must not rebroadcast the pending transaction")
				}
			}
		})
	}
}

func TestDelegationStateHonorsRPCBatchLimit(t *testing.T) {
	fake := &regressionRPC{codeHex: "0x6000", nonceHex: "0x1"}
	server := httptest.NewServer(fake)
	defer server.Close()
	chain := NewChain([]string{server.URL}, mainnetChainID)
	seats := make([]*Seat, 12)
	for i := range seats {
		seats[i] = &Seat{Address: common.BigToAddress(big.NewInt(int64(i + 1)))}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	codes, nonces, err := chain.delegationState(ctx, seats, true, nil)
	if err != nil {
		t.Fatalf("delegationState: %v", err)
	}
	if len(codes) != len(seats) || len(nonces) != len(seats) {
		t.Fatalf("returned lengths codes=%d nonces=%d", len(codes), len(nonces))
	}
	batches := fake.batches()
	if len(batches) == 0 {
		t.Fatal("no batch RPC observed")
	}
	for _, n := range batches {
		if n > 10 {
			t.Fatalf("RPC batch size %d exceeds the public limit of 10: %v", n, batches)
		}
	}
	if batches[0] != 10 {
		t.Fatalf("with nonces expected 5 seats per batch => 10 RPC requests, got %v", batches)
	}
	for i := range seats {
		if codes[i] == nil || nonces[i] == nil {
			t.Fatalf("seat %d missing RPC result", i)
		}
	}
}
