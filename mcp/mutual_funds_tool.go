package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"regexp"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	kiteconnect "github.com/zerodha/gokiteconnect/v4"
	"github.com/zerodha/kite-mcp-server/kc"
)

type MutualFundsTool struct{}

var mutualFundsSchema = json.RawMessage(`{
	"type": "object",
	"properties": {
		"mode": {
			"type": "string",
			"description": "Operation mode: holdings=mutual fund holdings via Coin, nav=latest available NAV by ISIN",
			"enum": ["holdings", "nav"]
		},
		"isin": {
			"type": "string",
			"description": "Required for nav: mutual fund ISIN. Lookup returns only the latest NAV and its actual valuation date; historical dates are not supported."
		}
	},
	"required": ["mode"]
}`)

func (*MutualFundsTool) Definition() *mcp.Tool {
	return newDataTool("mutual_funds",
		"Retrieve mutual fund data from Coin (Zerodha's mutual fund platform). Use mode=holdings to get all mutual fund holdings, or mode=nav with an ISIN to retrieve its latest available NAV without needing a holding.",
		mutualFundsSchema,
		mutualFundsOutputSchema,
	)
}

func (*MutualFundsTool) Handler(manager *kc.Manager) ToolHandler {
	handler := NewToolHandler(manager)
	return func(ctx context.Context, request *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		args := GetArguments(request)
		mode := SafeAssertString(args["mode"], "")

		switch mode {
		case "holdings":
			return handler.WithKiteClientContext(ctx, request, "mutual_funds_holdings", func(client *kiteconnect.Client) (*mcp.CallToolResult, error) {
				holdings, err := client.GetMFHoldings()
				if err != nil {
					return NewToolResultError("Failed to get mutual fund holdings"), nil
				}
				return handler.MarshalResponse(holdings, "mutual_funds_holdings")
			})

		case "nav":
			// Do not silently substitute the latest NAV for a requested date.
			for key := range args {
				if key != "mode" && key != "isin" {
					return NewToolResultError("Latest NAV lookup accepts only mode and isin. Historical dates are not supported."), nil
				}
			}
			isin, ok := args["isin"].(string)
			isin = strings.ToUpper(strings.TrimSpace(isin))
			if !ok || !mutualFundISINPattern.MatchString(isin) {
				return NewToolResultError("A valid 12-character mutual fund ISIN is required for mode=nav"), nil
			}
			return handler.WithKiteClientContext(ctx, request, "mutual_funds_nav", func(client *kiteconnect.Client) (*mcp.CallToolResult, error) {
				instruments, err := client.GetMFInstruments()
				if err != nil {
					return NewToolResultError("Failed to get mutual fund instruments"), nil
				}
				result, err := latestMutualFundNAV(instruments, isin)
				if err != nil {
					return NewToolResultError(err.Error()), nil
				}
				return handler.MarshalResponse(result, "mutual_funds_nav")
			})

		default:
			return NewToolResultError("Invalid mode. Must be one of: holdings, nav"), nil
		}
	}
}

// ISINs have a two-letter country prefix, nine alphanumeric characters and a
// final numeric check digit. Matching the instrument master decides existence.
var mutualFundISINPattern = regexp.MustCompile(`^[A-Z]{2}[A-Z0-9]{9}[0-9]$`)

type mutualFundNAVResult struct {
	ISIN          string   `json:"isin"`
	Status        string   `json:"status"`
	Scheme        *string  `json:"scheme"`
	Plan          *string  `json:"plan"`
	Option        *string  `json:"option"`
	NAV           *float64 `json:"nav"`
	ValuationDate *string  `json:"valuation_date"`
}

func latestMutualFundNAV(instruments kiteconnect.MFInstruments, isin string) (mutualFundNAVResult, error) {
	result := mutualFundNAVResult{ISIN: isin, Status: "not_found"}
	var fund *kiteconnect.MFInstrument
	for i := range instruments {
		if strings.ToUpper(strings.TrimSpace(instruments[i].Tradingsymbol)) != isin {
			continue
		}
		if fund != nil {
			return result, errors.New("Multiple mutual fund instruments match the ISIN")
		}
		fund = &instruments[i]
	}
	if fund == nil {
		return result, nil
	}
	result.Status = "missing_data"
	result.Scheme = &fund.Name
	result.Plan = &fund.Plan
	result.Option = &fund.DividendType
	if fund.LastPrice > 0 && !math.IsNaN(fund.LastPrice) && !math.IsInf(fund.LastPrice, 0) {
		result.NAV = &fund.LastPrice
	}
	if !fund.LastPriceDate.IsZero() {
		date := fund.LastPriceDate.Format(time.DateOnly)
		result.ValuationDate = &date
	}
	if result.NAV != nil && result.ValuationDate != nil {
		result.Status = "available"
	}
	return result, nil
}
