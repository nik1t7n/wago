package main

import (
	"context"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
)

// A cart sent from a business catalogue (orderMessage) carries no text: the person sees a card with the items, and
// the items themselves live on WhatsApp's side behind the order id and token. Before this file the mirror stored the
// card as an empty body, and a client that skips empty messages (the Maminy Recepty agent) never saw the cart: on
// 01-15.12.2026 46 carts in 39 chats were dropped, the customer asked «сколько будет?» and the agent asked back what
// they wanted. orderText makes the card readable; Session.orderDetails fetches the items for the seller's own number.

const orderDetailsTimeout = 10 * time.Second

// orderText is what the person reads on the cart card: the items when the order details are at hand, otherwise what
// the message itself carries (item count, total, the buyer's note).
func orderText(o *waE2E.OrderMessage, d *types.OrderDetails) string {
	// Not «Order»: WhatsApp's name for it read to the Maminy seller as an order already placed, and with no item list
	// it asked what the buyer wanted; named as a cart from the catalogue it answered with the total (spot test 15.12).
	head := "Cart from the WhatsApp catalogue"
	if t := o.GetOrderTitle(); t != "" {
		head += " «" + t + "»"
	}
	var facts []string
	count := int(o.GetItemCount())
	if d != nil && len(d.Products) > 0 {
		count = 0
		for _, p := range d.Products {
			count += max(p.Quantity, 1)
		}
	}
	if count > 0 {
		facts = append(facts, plural(count, "item", "items"))
	}
	if t := o.GetTotalAmount1000(); t > 0 {
		facts = append(facts, "total "+amount1000(t, o.GetTotalCurrencyCode()))
	}
	lines := []string{head}
	if len(facts) > 0 {
		lines[0] += ": " + strings.Join(facts, ", ")
	}
	if d != nil {
		scale := priceScale(o, d)
		for _, p := range d.Products {
			line := "- " + p.Name
			if p.VariantInfo.Properties != "" {
				line += " (" + p.VariantInfo.Properties + ")"
			}
			if p.Quantity > 1 {
				line += " × " + strconv.Itoa(p.Quantity)
			}
			if scale > 0 && p.Price > 0 {
				cur := p.Currency
				if cur == "" {
					cur = d.Price.Currency
				}
				line += ", " + amount1000(p.Price*1000/scale, cur)
			}
			lines = append(lines, line)
		}
	}
	if note := strings.TrimSpace(o.GetMessage()); note != "" {
		lines = append(lines, "Note: "+note)
	}
	return strings.Join(lines, "\n")
}

// priceScale says how many order-detail units make one unit of currency. WhatsApp writes money as amount×1000 in the
// message and the details' unit is not documented, so it is read off the one total both sides carry; with nothing to
// compare, prices are left out rather than shown a thousand times wrong (names and quantities are what matter, and
// the message's own total is always exact).
func priceScale(o *waE2E.OrderMessage, d *types.OrderDetails) int64 {
	msg, det := o.GetTotalAmount1000(), d.Price.Total
	switch {
	case msg <= 0 || det <= 0:
		return 0
	case det == msg:
		return 1000
	case det*1000 == msg:
		return 1
	}
	return 0
}

func amount1000(v int64, currency string) string {
	s := strconv.FormatInt(v/1000, 10)
	if frac := v % 1000; frac != 0 {
		s += strings.TrimRight(fmt.Sprintf(".%03d", frac), "0")
	}
	if currency != "" {
		s += " " + currency
	}
	return s
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.Itoa(n) + " " + many
}

// orderDetails asks WhatsApp for the items of a cart sent to this number. It runs inside the event handler on
// purpose: the answer arrives on the read loop (responses bypass the handler queue), and waiting keeps the cart ahead
// of the buyer's next message («сколько будет?») instead of letting that question overtake it.
func (s *Session) orderDetails(o *waE2E.OrderMessage) *types.OrderDetails {
	cli := s.Client()
	if cli == nil || o.GetOrderID() == "" || o.GetToken() == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), orderDetailsTimeout)
	defer cancel()
	d, err := cli.GetOrderDetails(ctx, o.GetOrderID(), o.GetToken())
	if err != nil {
		log.Printf("session %s: order %s details: %v", s.Name, o.GetOrderID(), err)
		return nil
	}
	return d
}
