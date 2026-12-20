package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

func cart() *waE2E.OrderMessage {
	return &waE2E.OrderMessage{OrderID: proto.String("9001"), Token: proto.String("dG9r"), ItemCount: proto.Int32(3),
		TotalAmount1000: proto.Int64(1250500), TotalCurrencyCode: proto.String("KGS"), Message: proto.String("без лука")}
}

func TestOrder(t *testing.T) {
	res := fakeRes{lids: map[string]string{}}
	learn := func(string, string) {}

	t.Run("a cart with no details still reads: count, exact total, note", func(t *testing.T) {
		c := convertMessage(msg(types.MessageInfo{ID: "O1", Timestamp: when, MessageSource: types.MessageSource{Chat: pnAli, Sender: pnAli}},
			&waE2E.Message{OrderMessage: cart()}), res, learn)
		want := "Cart from the WhatsApp catalogue: 3 items, total 1250.5 KGS\nNote: без лука"
		if c.Row == nil || c.Row.Body != want || c.Row.Kind != "orderMessage" {
			t.Fatalf("%q", c.Row.Body)
		}
	})

	details := func(total, p1, p2 int64) *types.OrderDetails {
		return &types.OrderDetails{Price: types.OrderPrice{Total: total, Currency: "KGS"}, Products: []types.OrderProduct{
			{Name: "Котлеты куриные", Quantity: 2, Price: p1, Currency: "KGS"},
			{Name: "Пельмени", Quantity: 1, Price: p2, VariantInfo: types.VariantInfo{Properties: "1 кг"}}}}
	}

	t.Run("details in the message's ×1000 unit give item prices", func(t *testing.T) {
		got := orderText(cart(), details(1250500, 350000, 550500))
		want := "Cart from the WhatsApp catalogue: 3 items, total 1250.5 KGS\n- Котлеты куриные × 2, 350 KGS\n- Пельмени (1 кг), 550.5 KGS\nNote: без лука"
		if got != want {
			t.Fatalf("%q", got)
		}
	})

	t.Run("details in whole units are scaled the same way", func(t *testing.T) {
		o := cart()
		o.TotalAmount1000 = proto.Int64(1250000)
		got := orderText(o, details(1250, 350, 550))
		if want := "Cart from the WhatsApp catalogue: 3 items, total 1250 KGS\n- Котлеты куриные × 2, 350 KGS\n- Пельмени (1 кг), 550 KGS\nNote: без лука"; got != want {
			t.Fatalf("%q", got)
		}
	})

	t.Run("a unit that matches neither leaves prices out instead of guessing", func(t *testing.T) {
		got := orderText(cart(), details(77, 350000, 550500))
		if want := "Cart from the WhatsApp catalogue: 3 items, total 1250.5 KGS\n- Котлеты куриные × 2\n- Пельмени (1 кг)\nNote: без лука"; got != want {
			t.Fatalf("%q", got)
		}
	})

	t.Run("an empty order message is not an empty body", func(t *testing.T) {
		if got := orderText(&waE2E.OrderMessage{}, nil); got != "Cart from the WhatsApp catalogue" {
			t.Fatalf("%q", got)
		}
	})
}

func TestOrderQuery(t *testing.T) {
	ask := func(t *testing.T, handler http.HandlerFunc) (*types.OrderDetails, error) {
		srv := httptest.NewServer(handler)
		defer srv.Close()
		was := orderQueryURL
		orderQueryURL = srv.URL
		defer func() { orderQueryURL = was }()
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		defer cancel()
		return queryOrder(ctx, "77@lid", "9001", "secret-token")
	}
	answer := func(status int, body string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status); _, _ = w.Write([]byte(body)) }
	}
	order := func(products, prices string) string {
		return `{"data":{"xwa_checkout_get_order_info":{"order":{"creation_time_stamp":1,"products":[` + products +
			`],"price_details":` + prices + `}}}}`
	}
	hidden := `{"subtotal_amount":null,"currency":null,"total_amount":null}`

	t.Run("the query names the seller, the cart and its token; a shop without prices still lists its items", func(t *testing.T) {
		var sent struct {
			Doc       string `json:"doc_id"`
			Variables struct {
				Request struct {
					Order struct {
						Jid, ID string
						Token   struct {
							Value string `json:"sensitive_string_value"`
						}
					}
				}
			}
		}
		d, err := ask(t, func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewDecoder(r.Body).Decode(&sent)
			answer(200, order(`{"id":"1","name":"Манты, 900 г","price":null,"currency":null,"variant_info":{"variant_properties":[]},"quantity":1},
				{"id":"2","name":"Пельмени 450 г","price":null,"currency":null,"variant_info":null,"quantity":2}`, hidden))(w, r)
		})
		if err != nil {
			t.Fatal(err)
		}
		if o := sent.Variables.Request.Order; sent.Doc != orderQueryDoc || o.Jid != "77@lid" || o.ID != "9001" || o.Token.Value != "secret-token" {
			t.Fatalf("%+v", sent)
		}
		want := "Cart from the WhatsApp catalogue: 3 items\n- Манты, 900 г\n- Пельмени 450 г × 2"
		if got := orderText(&waE2E.OrderMessage{ItemCount: proto.Int32(3)}, d); got != want {
			t.Fatalf("%q", got)
		}
	})

	t.Run("prices and variants come through, an unknown variant costs nothing", func(t *testing.T) {
		d, err := ask(t, answer(200, order(`{"name":"Котлеты","price":"350000","currency":"KGS","quantity":2,
			"variant_info":{"variant_properties":[{"name":"вес","value":"1 кг"},"острые",7]}},{"name":"Пельмени","price":550500,"currency":"KGS","quantity":1}`,
			`{"subtotal_amount":"1250500","currency":"KGS","total_amount":1250500}`)))
		if err != nil {
			t.Fatal(err)
		}
		want := "Cart from the WhatsApp catalogue: 3 items, total 1250.5 KGS\n- Котлеты (вес: 1 кг, острые) × 2, 350 KGS\n- Пельмени, 550.5 KGS\nNote: без лука"
		if got := orderText(cart(), d); got != want {
			t.Fatalf("%q", got)
		}
	})

	t.Run("a list shorter than the cart says so", func(t *testing.T) {
		got := orderText(&waE2E.OrderMessage{ItemCount: proto.Int32(89)}, &types.OrderDetails{Products: []types.OrderProduct{{Name: "Манты", Quantity: 1}}})
		if want := "Cart from the WhatsApp catalogue: 89 items\n- Манты\nThe list is incomplete: 88 more items are not shown"; got != want {
			t.Fatalf("%q", got)
		}
	})

	for name, h := range map[string]http.HandlerFunc{
		"refused":    answer(200, `{"data":{"xwa_checkout_get_order_info":null},"errors":[{"message":"bad secret-token","code":1675030}]}`),
		"down":       answer(503, "secret-token"),
		"other":      answer(200, "<html>secret-token"),
		"empty":      answer(200, order("", hidden)),
		"no answer ": func(_ http.ResponseWriter, r *http.Request) { <-time.After(600 * time.Millisecond) },
	} {
		t.Run("no items, no token in the log: "+name, func(t *testing.T) {
			d, err := ask(t, h)
			if d != nil || err == nil || strings.Contains(err.Error(), "secret-token") {
				t.Fatalf("%v %v", d, err)
			}
		})
	}
}

func TestLinkPreview(t *testing.T) {
	res := fakeRes{lids: map[string]string{}}
	src := types.MessageSource{Chat: pnAli, Sender: pnAli}
	c := convertMessage(msg(types.MessageInfo{ID: "U1", Timestamp: when, MessageSource: src},
		&waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: proto.String("https://www.instagram.com/malika.cooks"),
			MatchedText: proto.String("https://www.instagram.com/malika.cooks"),
			Title:       proto.String("Малика (@malika.cooks) • Instagram"),
			Description: proto.String("1 075 подписчиков, 312 подписок, 96 публикаций")}}), res, func(string, string) {})
	want := "https://www.instagram.com/malika.cooks\nМалика (@malika.cooks) • Instagram\n1 075 подписчиков, 312 подписок, 96 публикаций"
	if c.Row.Body != want {
		t.Fatalf("%q", c.Row.Body)
	}
	if got := withPreview("Вот наш сайт maminy.kg Мамины рецепты", "Мамины рецепты", ""); got != "Вот наш сайт maminy.kg Мамины рецепты" {
		t.Fatalf("repeated part: %q", got)
	}
}
