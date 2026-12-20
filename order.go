package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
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

const orderDetailsTimeout = 5 * time.Second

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
	count, listed := int(o.GetItemCount()), 0
	if d != nil && len(d.Products) > 0 {
		for _, p := range d.Products {
			listed += max(p.Quantity, 1)
		}
		count = max(count, listed)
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
		if missing := count - listed; listed > 0 && missing > 0 {
			// Never let a cut list pass for the whole cart: its sum would be wrong.
			lines = append(lines, "The list is incomplete: "+plural(missing, "more item is", "more items are")+" not shown")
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

// The items come from the query WhatsApp Web itself makes when the seller opens a cart: HTTPS to the catalogue API, not an
// IQ on the socket. whatsmeow's GetOrderDetails asks the old IQ (fb:thrift_iq), which WhatsApp retired: 501
// feature-not-implemented on every cart since 16.12.2026. Checked on a real cart on 20.12.2026: names and quantities in
// 0.6-0.8 s, the seller named by LID or by phone; a shop that hides prices gets null for them. fazer-ai/whatsapp-connector
// measured the same query first (MIT, internal/engine/whatsmeow/order.go).
//
// The document id names the query; the access token is the WhatsApp Web page's own public client token, the same for
// everyone, and no account credential goes with it. Both are WhatsApp's internals and may change without notice: then the
// cart keeps its short text and the log says why.
const (
	orderQueryDoc   = "26593811266898374"
	orderQueryToken = "WA|787118555984857|7bb1544a3599aa180ac9a3f7688ba243"
)

var orderQueryURL = "https://graph.whatsapp.com/graphql/catalog"

var orderQueryClient = &http.Client{}

// orderDetails asks WhatsApp for the items of a cart sent to this number. It runs inside the event handler on purpose:
// waiting keeps the cart ahead of the buyer's next message («сколько будет?») instead of letting that question overtake
// it. Every message behind the cart waits too, hence the short timeout.
func (s *Session) orderDetails(o *waE2E.OrderMessage) *types.OrderDetails {
	if o.GetOrderID() == "" || o.GetToken() == "" {
		return nil
	}
	seller := o.GetSellerJID()
	if cli := s.Client(); seller == "" && cli != nil {
		seller = cli.Store.GetJID().ToNonAD().String()
	}
	ctx, cancel := context.WithTimeout(context.Background(), orderDetailsTimeout)
	defer cancel()
	d, err := queryOrder(ctx, seller, o.GetOrderID(), o.GetToken())
	if err != nil {
		log.Printf("session %s: order %s details: %v", s.Name, o.GetOrderID(), err)
		return nil
	}
	return d
}

// queryOrder never puts WhatsApp's answer into an error: it may repeat the query, and the query holds the cart's token.
func queryOrder(ctx context.Context, seller, id, token string) (*types.OrderDetails, error) {
	body, err := json.Marshal(map[string]any{
		"access_token": orderQueryToken, "doc_id": orderQueryDoc, "lang": "en_US",
		"variables": map[string]any{"request": map[string]any{"order": map[string]any{
			"jid": seller, "id": id, "token": map[string]string{"sensitive_string_value": token},
			"image_dimensions": map[string]int{"width": 80, "height": 80}}}}})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, orderQueryURL, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	res, err := orderQueryClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the catalogue answered %d", res.StatusCode)
	}
	var answer struct {
		Data struct {
			Info struct {
				Order *struct {
					Products []struct {
						ID       string      `json:"id"`
						Name     string      `json:"name"`
						Price    orderAmount `json:"price"`
						Currency string      `json:"currency"`
						Quantity int         `json:"quantity"`
						Variant  struct {
							Properties []orderProperty `json:"variant_properties"`
						} `json:"variant_info"`
					} `json:"products"`
					Price struct {
						Subtotal orderAmount `json:"subtotal_amount"`
						Total    orderAmount `json:"total_amount"`
						Currency string      `json:"currency"`
					} `json:"price_details"`
				} `json:"order"`
			} `json:"xwa_checkout_get_order_info"`
		} `json:"data"`
		Errors []struct {
			Code int `json:"code"`
		} `json:"errors"`
	}
	if json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(&answer) != nil {
		return nil, errors.New("the catalogue's answer has another shape")
	}
	if len(answer.Errors) > 0 {
		return nil, fmt.Errorf("the catalogue refused the query, code %d", answer.Errors[0].Code)
	}
	order := answer.Data.Info.Order
	if order == nil || len(order.Products) == 0 {
		return nil, errors.New("the catalogue's answer has no items")
	}
	d := &types.OrderDetails{Price: types.OrderPrice{Subtotal: int64(order.Price.Subtotal), Total: int64(order.Price.Total),
		Currency: order.Price.Currency}}
	for _, p := range order.Products {
		var properties []string
		for _, v := range p.Variant.Properties {
			if v != "" {
				properties = append(properties, string(v))
			}
		}
		d.Products = append(d.Products, types.OrderProduct{ID: p.ID, Name: p.Name, Price: int64(p.Price), Currency: p.Currency,
			Quantity: p.Quantity, VariantInfo: types.VariantInfo{Properties: strings.Join(properties, ", ")}})
	}
	return d, nil
}

// orderAmount reads an amount written as "350000", as 350000 or as null. Anything else is no price: a cart without
// prices is still a cart.
type orderAmount int64

func (a *orderAmount) UnmarshalJSON(b []byte) error {
	n, _ := strconv.ParseInt(strings.Trim(string(b), `"`), 10, 64)
	*a = orderAmount(n)
	return nil
}

// orderProperty is one property of a product's variant, {"name", "value"} or a plain string. No cart with a variant has
// been seen yet, so an unknown shape is left out and never costs the rest of the cart.
type orderProperty string

func (v *orderProperty) UnmarshalJSON(b []byte) error {
	var plain string
	var pair struct{ Name, Value string }
	if json.Unmarshal(b, &plain) == nil {
		*v = orderProperty(plain)
	} else if json.Unmarshal(b, &pair) == nil && pair.Value != "" {
		*v = orderProperty(strings.TrimPrefix(pair.Name+": "+pair.Value, ": "))
	}
	return nil
}
