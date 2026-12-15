package main

import (
	"testing"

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
