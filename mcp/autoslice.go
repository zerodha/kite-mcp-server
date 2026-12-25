package mcp

import (
	"fmt"

	kiteconnect "github.com/zerodha/gokiteconnect/v4"
)

// placedOrder adds a summary when Kite did not accept every child of an
// autosliced order. Kite reports such a request as a success.
type placedOrder struct {
	kiteconnect.OrderResponse
	Message string `json:"message,omitempty"`
}

func newPlacedOrder(resp kiteconnect.OrderResponse) placedOrder {
	_, message := autosliceProblem(resp.Children)
	return placedOrder{OrderResponse: resp, Message: message}
}

// autosliceProblem returns a title and message for child orders that Kite did
// not accept. Both are empty when there are none.
func autosliceProblem(children []kiteconnect.OrderChild) (title, message string) {
	var accepted, rejected int
	for _, child := range children {
		switch {
		case child.Error != nil:
			rejected++
		case child.OrderID != "":
			accepted++
		}
	}
	total := len(children)
	if accepted == total {
		return "", ""
	}
	if rejected == total {
		return "Kite rejected every child order", fmt.Sprintf("Kite rejected all %d child orders. Check orders and trades before trying again.", total)
	}
	message = fmt.Sprintf("Kite accepted %d of %d child orders.", accepted, total)
	if rejected > 0 {
		message += fmt.Sprintf(" Rejected: %d.", rejected)
	}
	if unconfirmed := total - accepted - rejected; unconfirmed > 0 {
		message += fmt.Sprintf(" Not confirmed: %d.", unconfirmed)
	}
	return "Some child orders were not accepted", message + " Check orders and trades before placing the rest."
}

func autosliceRows(children []kiteconnect.OrderChild) []browserOrderRow {
	rows := make([]browserOrderRow, len(children))
	for i, child := range children {
		value := "Not confirmed"
		switch {
		case child.Error != nil && child.Error.Message != "":
			value = "Rejected: " + child.Error.Message
		case child.Error != nil:
			value = "Rejected"
		case child.OrderID != "":
			value = "Accepted: " + child.OrderID
		}
		rows[i] = browserOrderRow{Label: fmt.Sprintf("Child order %d", i+1), Value: value}
	}
	return rows
}
