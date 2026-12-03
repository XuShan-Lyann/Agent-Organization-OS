// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//      http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package chain

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/the-open-agent/openagent/util"
)

func TestPackFunctionDataRoundTripsTuple(t *testing.T) {
	callData, err := packFunctionData("save", `{"key":"k1","field":"f1","value":"v1"}`, "en")
	if err != nil {
		t.Fatalf("packFunctionData: %v", err)
	}
	if len(callData) < 4 {
		t.Fatalf("call data too short: %x", callData)
	}
	wantSelector := crypto.Keccak256([]byte("save((string,string,string))"))[:4]
	if string(callData[:4]) != string(wantSelector) {
		t.Fatalf("selector = %x, want %x", callData[:4], wantSelector)
	}

	tupleType, err := abi.NewType("tuple", "", []abi.ArgumentMarshaling{
		{Name: "key", Type: "string"},
		{Name: "field", Type: "string"},
		{Name: "value", Type: "string"},
	})
	if err != nil {
		t.Fatalf("tuple type: %v", err)
	}
	args := abi.Arguments{{Type: tupleType}}
	values, err := args.Unpack(callData[4:])
	if err != nil {
		t.Fatalf("unpack: %v", err)
	}
	if len(values) != 1 {
		t.Fatalf("unpacked %d values, want 1", len(values))
	}
	decoded, ok := values[0].(struct {
		Key   string `json:"key"`
		Field string `json:"field"`
		Value string `json:"value"`
	})
	if !ok {
		t.Fatalf("unexpected tuple type %T", values[0])
	}
	if decoded.Key != "k1" || decoded.Field != "f1" || decoded.Value != "v1" {
		t.Fatalf("decoded tuple = %+v", decoded)
	}
}

func TestPackFunctionDataRejectsBadJSON(t *testing.T) {
	if _, err := packFunctionData("save", `{"key":`, "en"); err == nil {
		t.Fatal("packFunctionData accepted malformed JSON")
	}
}

func TestEthereumQueryMatchesReceiptLogs(t *testing.T) {
	saved := ethereumUploadData{Key: "k1", Field: "f1", Value: "v1"}
	logData := packThreeStrings(t, saved.Key, saved.Field, saved.Value)

	txHash := common.HexToHash("0x1234")
	blockHash := common.HexToHash("0x5678")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode request: %v", err)
			return
		}
		if req.Method != "eth_getTransactionReceipt" {
			t.Errorf("unexpected RPC method %q", req.Method)
			return
		}
		result := map[string]interface{}{
			"transactionHash":   txHash.Hex(),
			"transactionIndex":  "0x0",
			"blockHash":         blockHash.Hex(),
			"blockNumber":       "0x10",
			"cumulativeGasUsed": "0x5208",
			"gasUsed":           "0x5208",
			"effectiveGasPrice": "0x1",
			"status":            "0x1",
			"type":              "0x0",
			"logsBloom":         "0x" + strings.Repeat("00", 256),
			"logs": []map[string]interface{}{{
				"address":          common.Address{}.Hex(),
				"topics":           []string{},
				"data":             hexutil.Encode(logData),
				"blockNumber":      "0x10",
				"transactionHash":  txHash.Hex(),
				"transactionIndex": "0x0",
				"blockHash":        blockHash.Hex(),
				"logIndex":         "0x0",
				"removed":          false,
			}},
		}
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"jsonrpc": "2.0",
			"id":      json.RawMessage(req.ID),
			"result":  result,
		})
	}))
	defer server.Close()

	rpc, err := ethclient.Dial(server.URL)
	if err != nil {
		t.Fatalf("ethclient.Dial: %v", err)
	}
	defer rpc.Close()
	client := &EthereumClient{Client: rpc}

	wantData := string(util.StructToJson(saved))
	got, err := client.Query(txHash.Hex(), wantData, "en")
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if !strings.Contains(got, "Matched") || !strings.Contains(got, "block [16]") {
		t.Fatalf("unexpected query result: %q", got)
	}

	mismatched, err := client.Query(txHash.Hex(), `{"key":"other"}`, "en")
	if err != nil {
		t.Fatalf("Query mismatched: %v", err)
	}
	if !strings.Contains(mismatched, "Mismatched") {
		t.Fatalf("expected mismatch, got %q", mismatched)
	}
}

func packThreeStrings(t *testing.T, a, b, c string) []byte {
	t.Helper()
	stringType, err := abi.NewType("string", "", nil)
	if err != nil {
		t.Fatalf("abi.NewType: %v", err)
	}
	args := abi.Arguments{{Type: stringType}, {Type: stringType}, {Type: stringType}}
	packed, err := args.Pack(a, b, c)
	if err != nil {
		t.Fatalf("pack event data: %v", err)
	}
	return packed
}
