package mcp

import (
	"fmt"
	"io"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
)

// Synthetic instrument master. The scheme has been renamed, plan variants have
// distinct ISINs, and the last rows exercise incomplete valuation data.
const mfNAVFixture = `tradingsymbol,amc,name,purchase_allowed,redemption_allowed,minimum_purchase_amount,purchase_amount_multiplier,minimum_additional_purchase_amount,minimum_redemption_quantity,redemption_quantity_multiplier,dividend_type,scheme_type,plan,settlement_type,last_price,last_price_date
INF000A00001,TEST_MF,Renamed Example Fund - Direct - Growth,1,1,1000,1,100,1,0.01,growth,equity,direct,T2,123.45,2026-12-24
INF000A00002,TEST_MF,Renamed Example Fund - Regular - Growth,1,1,1000,1,100,1,0.01,growth,equity,regular,T2,118.75,2026-12-24
INF000A00003,TEST_MF,Example Fund - Missing Price,1,1,1000,1,100,1,0.01,payout,debt,direct,T2,0,2026-12-24
INF000A00004,TEST_MF,Example Fund - Missing Date,1,1,1000,1,100,1,0.01,growth,debt,direct,T2,22.5,
INF000A00005,TEST_MF,Example Fund - Missing Both,1,1,1000,1,100,1,0.01,growth,debt,direct,T2,0,
`

func TestMutualFundsNAVLatest(t *testing.T) {
	var calls atomic.Int32
	manager := readContractManager(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		require.Equal(t, http.MethodGet, r.Method)
		// In particular, the lookup must not query the person's holdings.
		require.Equal(t, "/mf/instruments", r.URL.Path)
		w.Header().Set("Content-Type", "text/csv")
		_, err := io.WriteString(w, mfNAVFixture)
		require.NoError(t, err)
	})
	tests := []struct {
		input string
		want  map[string]any
	}{
		{" inf000a00001 ", map[string]any{"isin": "INF000A00001", "status": "available", "scheme": "Renamed Example Fund - Direct - Growth", "plan": "direct", "option": "growth", "nav": 123.45, "valuation_date": "2026-12-24"}},
		{"INF000A00002", map[string]any{"isin": "INF000A00002", "status": "available", "scheme": "Renamed Example Fund - Regular - Growth", "plan": "regular", "option": "growth", "nav": 118.75, "valuation_date": "2026-12-24"}},
		{"INF000A00003", map[string]any{"isin": "INF000A00003", "status": "missing_data", "scheme": "Example Fund - Missing Price", "plan": "direct", "option": "payout", "nav": nil, "valuation_date": "2026-12-24"}},
		{"INF000A00004", map[string]any{"isin": "INF000A00004", "status": "missing_data", "scheme": "Example Fund - Missing Date", "plan": "direct", "option": "growth", "nav": 22.5, "valuation_date": nil}},
		{"INF000A00005", map[string]any{"isin": "INF000A00005", "status": "missing_data", "scheme": "Example Fund - Missing Both", "plan": "direct", "option": "growth", "nav": nil, "valuation_date": nil}},
		{"INF000A00009", map[string]any{"isin": "INF000A00009", "status": "not_found", "scheme": nil, "plan": nil, "option": nil, "nav": nil, "valuation_date": nil}},
	}
	tool := &MutualFundsTool{}
	for _, tc := range tests {
		t.Run(tc.input, func(t *testing.T) {
			result := callReadContract(t, tool, manager, map[string]any{"mode": "nav", "isin": tc.input})
			require.Equal(t, tc.want, validateStructuredOutput(t, tool.Definition(), result))
			require.Equal(t, tc.want, readContractJSON(t, result))
		})
	}
	require.EqualValues(t, len(tests), calls.Load())
}

func TestMutualFundsNAVRejectsHistoricalAndInvalidInputs(t *testing.T) {
	var calls atomic.Int32
	manager := readContractManager(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	})
	for _, args := range []map[string]any{
		{"mode": "nav"},
		{"mode": "nav", "isin": nil},
		{"mode": "nav", "isin": 123456789012},
		{"mode": "nav", "isin": ""},
		{"mode": "nav", "isin": "INF000A-0001"},
		{"mode": "nav", "isin": "INF000A0000X"},
		{"mode": "nav", "isin": "INF000A00001", "date": "2026-12-23"},
		{"mode": "nav", "isin": "INF000A00001", "valuation_date": "2026-12-23"},
		{"mode": "historical_nav", "isin": "INF000A00001", "date": "2026-12-23"},
	} {
		t.Run(fmt.Sprint(args), func(t *testing.T) {
			result := callReadContract(t, &MutualFundsTool{}, manager, args)
			require.True(t, result.IsError)
			require.Nil(t, result.StructuredContent)
		})
	}
	require.Zero(t, calls.Load(), "invalid input must not reach Kite")
}

func TestMutualFundsNAVDistinguishesUpstreamError(t *testing.T) {
	manager := readContractManager(t, func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/mf/instruments", r.URL.Path)
		w.WriteHeader(http.StatusInternalServerError)
	})
	result := callReadContract(t, &MutualFundsTool{}, manager, map[string]any{"mode": "nav", "isin": "INF000A00001"})
	require.True(t, result.IsError)
	require.Nil(t, result.StructuredContent)
}
