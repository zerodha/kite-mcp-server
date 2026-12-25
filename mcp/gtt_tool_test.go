package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"sync/atomic"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
)

func callGTTTool(t *testing.T, handler ToolHandler, args map[string]any) *sdk.CallToolResult {
	t.Helper()
	raw, err := json.Marshal(args)
	require.NoError(t, err)
	req := &sdk.CallToolRequest{
		Params: &sdk.CallToolParamsRaw{Arguments: raw},
		Extra:  &sdk.RequestExtra{Header: http.Header{"X-Kite-Session-Id": []string{"approval-test"}}},
	}
	result, err := handler(context.Background(), req)
	require.NoError(t, err)
	require.NotNil(t, result)
	return result
}

func TestGTTProductRequiredForPlaceAndModify(t *testing.T) {
	for _, mode := range []string{"place", "modify"} {
		for _, tc := range []struct {
			name    string
			set     bool
			product any
		}{
			{name: "omitted", set: false},
			{name: "empty", set: true, product: ""},
			{name: "unsupported", set: true, product: "INVALID"},
		} {
			for _, triggerType := range []string{"single", "two-leg"} {
				t.Run(mode+"/"+triggerType+"/"+tc.name, func(t *testing.T) {
					var requests atomic.Int32
					manager := approvalTestManager(t, func(w http.ResponseWriter, _ *http.Request) {
						requests.Add(1)
						http.Error(w, "unexpected Kite request", http.StatusInternalServerError)
					})
					args := map[string]any{
						"mode":             mode,
						"exchange":         "NFO",
						"tradingsymbol":    "NIFTY25JANFUT",
						"last_price":       24000,
						"transaction_type": "BUY",
						"trigger_type":     triggerType,
					}
					if mode == "modify" {
						args["trigger_id"] = 123
					}
					if triggerType == "single" {
						args["trigger_value"] = 23800
						args["quantity"] = 75
						args["limit_price"] = 23805
					} else {
						args["upper_trigger_value"] = 24500
						args["upper_quantity"] = 75
						args["upper_limit_price"] = 24505
						args["lower_trigger_value"] = 23500
						args["lower_quantity"] = 75
						args["lower_limit_price"] = 23495
					}
					if tc.set {
						args["product"] = tc.product
					}

					result := callGTTTool(t, (&GTTTool{}).Handler(manager), args)
					require.True(t, result.IsError)
					require.Contains(t, result.Content[0].(*sdk.TextContent).Text, "parameter 'product'")
					require.Zero(t, requests.Load(), "missing or invalid product must be rejected before sending a Kite request")
				})
			}
		}
	}
}

func TestGTTListAndDeleteDoNotRequireProduct(t *testing.T) {
	t.Run("list", func(t *testing.T) {
		var gotMethod, gotPath string
		manager := approvalTestManager(t, func(w http.ResponseWriter, r *http.Request) {
			gotMethod = r.Method
			gotPath = r.URL.Path
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"success","data":[]}`))
		})
		result := callGTTTool(t, (&GTTTool{}).Handler(manager), map[string]any{"mode": "list"})
		require.False(t, result.IsError)
		require.Equal(t, http.MethodGet, gotMethod)
		require.Equal(t, "/gtt/triggers", gotPath)
	})

	t.Run("delete", func(t *testing.T) {
		var gotMethod, gotPath string
		manager := approvalTestManager(t, func(w http.ResponseWriter, r *http.Request) {
			gotMethod = r.Method
			gotPath = r.URL.Path
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"success","data":{"trigger_id":123}}`))
		})
		result := callGTTTool(t, (&GTTTool{}).Handler(manager), map[string]any{
			"mode":       "delete",
			"trigger_id": 123,
		})
		require.False(t, result.IsError)
		require.Equal(t, http.MethodDelete, gotMethod)
		require.Equal(t, "/gtt/triggers/123", gotPath)
	})
}

func TestGTTModifySendsExplicitProductOnEveryLeg(t *testing.T) {
	cases := []struct {
		name          string
		exchange      string
		tradingsymbol string
		product       string
		triggerType   string
		expectedLegs  int
	}{
		{
			name:          "single/NFO/NRML",
			exchange:      "NFO",
			tradingsymbol: "NIFTY25JANFUT",
			product:       "NRML",
			triggerType:   "single",
			expectedLegs:  1,
		},
		{
			name:          "two-leg/NFO/NRML",
			exchange:      "NFO",
			tradingsymbol: "NIFTY25JANFUT",
			product:       "NRML",
			triggerType:   "two-leg",
			expectedLegs:  2,
		},
		{
			name:          "single/NSE/MTF",
			exchange:      "NSE",
			tradingsymbol: "INFY",
			product:       "MTF",
			triggerType:   "single",
			expectedLegs:  1,
		},
		{
			name:          "two-leg/NSE/MTF",
			exchange:      "NSE",
			tradingsymbol: "INFY",
			product:       "MTF",
			triggerType:   "two-leg",
			expectedLegs:  2,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var gotMethod, gotPath, gotType, gotOrdersRaw string
			manager := approvalTestManager(t, func(w http.ResponseWriter, r *http.Request) {
				gotMethod = r.Method
				gotPath = r.URL.Path
				require.NoError(t, r.ParseForm())
				gotType = r.FormValue("type")
				gotOrdersRaw = r.FormValue("orders")
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"status":"success","data":{"trigger_id":123}}`))
			})

			args := map[string]any{
				"mode":             "modify",
				"trigger_id":       123,
				"exchange":         tc.exchange,
				"tradingsymbol":    tc.tradingsymbol,
				"last_price":       1500,
				"transaction_type": "BUY",
				"product":          tc.product,
				"trigger_type":     tc.triggerType,
			}
			if tc.triggerType == "single" {
				args["trigger_value"] = 1450
				args["quantity"] = 10
				args["limit_price"] = 1455
			} else {
				args["upper_trigger_value"] = 1600
				args["upper_quantity"] = 10
				args["upper_limit_price"] = 1605
				args["lower_trigger_value"] = 1400
				args["lower_quantity"] = 10
				args["lower_limit_price"] = 1395
			}

			result := callGTTTool(t, (&GTTTool{}).Handler(manager), args)
			require.False(t, result.IsError)
			require.Equal(t, http.MethodPut, gotMethod)
			require.Equal(t, "/gtt/triggers/123", gotPath)
			require.Equal(t, tc.triggerType, gotType)

			var orders []struct {
				Exchange      string `json:"exchange"`
				TradingSymbol string `json:"tradingsymbol"`
				Product       string `json:"product"`
			}
			require.NoError(t, json.Unmarshal([]byte(gotOrdersRaw), &orders))
			require.Len(t, orders, tc.expectedLegs)
			for i, order := range orders {
				require.Equal(t, tc.product, order.Product, "leg %d product mismatch", i)
				require.Equal(t, tc.exchange, order.Exchange, "leg %d exchange mismatch", i)
				require.Equal(t, tc.tradingsymbol, order.TradingSymbol, "leg %d tradingsymbol mismatch", i)
			}
		})
	}
}

func TestGTTSchemaDescribesProductRequiredForPlaceAndModify(t *testing.T) {
	var schema struct {
		Properties map[string]struct {
			Description string   `json:"description"`
			Enum        []string `json:"enum"`
		} `json:"properties"`
	}
	require.NoError(t, json.Unmarshal(gttSchema, &schema))
	product := schema.Properties["product"]
	require.Contains(t, product.Description, "place and modify")
	require.Equal(t, []string{"CNC", "NRML", "MIS", "MTF"}, product.Enum)
}
