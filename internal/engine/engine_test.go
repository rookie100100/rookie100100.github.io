package engine

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func setup(t *testing.T) (*Exchange, *time.Time, *Market, int64, int64, int64) {
	now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	x := New(nil, func() time.Time { return now })
	admin, _, _ := x.Login("admin", "", "a")
	alice, _, _ := x.Login("alice_a", "1234", "b")
	bob, _, _ := x.Login("bob_b", "1234", "c")
	m, err := x.Propose(alice.ID, MarketSpec{Question: "Will it rain?", Kind: Binary})
	if err != nil || m.Status != Open {
		t.Fatalf("propose: %v %v", err, m)
	}
	if x.Summary(m).Proposer != "alice_a" {
		t.Fatal("proposer should show")
	}
	return x, &now, m, admin.ID, alice.ID, bob.ID
}

func order(t *testing.T, x *Exchange, uid int64, m *Market, s Side, p, q int64, ao bool) *OrderResult {
	t.Helper()
	r, err := x.PlaceOrder(uid, OrderReq{MarketID: m.ID, Side: s, Price: p, Qty: q, AuctionOnly: ao})
	if err != nil {
		t.Fatalf("order: %v", err)
	}
	return r
}

func TestContinuous(t *testing.T) {
	x, _, m, _, a, b := setup(t)
	x.Action(m.ID, "open", 0, nil)
	order(t, x, a, m, Sell, 60, 5, false)
	r := order(t, x, b, m, Buy, 65, 4, false)
	if r.Filled != 4 || x.pos[pkey{b, m.ID}].Qty != 4 || x.last[m.ID] != 60 {
		t.Fatalf("fill wrong: %+v", r)
	}
	// No wash trading: alice's bid crossing her own ask is refused.
	if _, err := x.PlaceOrder(a, OrderReq{MarketID: m.ID, Side: Buy, Price: 70, Qty: 1}); err == nil || len(m.Asks) != 1 {
		t.Fatalf("wash trade should be refused (asks=%d)", len(m.Asks))
	}
	if _, err := x.PlaceOrder(a, OrderReq{MarketID: m.ID, Side: Buy, Price: 50, Qty: 1, AuctionOnly: true}); err == nil {
		t.Fatal("auction-only should be refused when open")
	}
	x.Action(m.ID, "settle", 100, nil)
	if pnl := x.MeView(b).PnL; pnl != 4*40 {
		t.Fatalf("pnl %v", pnl)
	}
}

func TestAuction(t *testing.T) {
	x, now, m, _, a, b := setup(t)
	end := now.Add(time.Minute)
	x.Action(m.ID, "auction", 0, &end)
	order(t, x, a, m, Buy, 60, 2, false)
	order(t, x, a, m, Buy, 50, 3, true)
	order(t, x, b, m, Sell, 40, 3, false)
	order(t, x, b, m, Sell, 55, 2, true)
	if _, err := x.PlaceOrder(a, OrderReq{MarketID: m.ID, Side: Sell, Price: 45, Qty: 1}); err == nil {
		t.Fatal("crossing own order should be refused in auction")
	}
	p, v, ok := Clearing(m)
	if !ok || v != 3 {
		t.Fatalf("clearing %d %d", p, v)
	}
	*now = now.Add(2 * time.Minute)
	x.Tick()
	if m.Status != Open || x.volume[m.ID] != 3 {
		t.Fatalf("not uncrossed: %s vol=%d", m.Status, x.volume[m.ID])
	}
	for _, o := range append(m.Bids, m.Asks...) {
		if o.AuctionOnly {
			t.Fatal("auction-only order survived")
		}
	}
}

func TestExpiry(t *testing.T) {
	x, now, m, _, a, _ := setup(t)
	x.Action(m.ID, "open", 0, nil)
	exp := now.Add(30 * time.Second)
	if _, err := x.PlaceOrder(a, OrderReq{MarketID: m.ID, Side: Buy, Price: 40, Qty: 1, Expires: &exp}); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(31 * time.Second)
	x.Tick()
	if len(m.Bids) != 0 {
		t.Fatal("order should have expired")
	}
}

func TestPositionLimit(t *testing.T) {
	x, _, m, _, a, b := setup(t)
	x.Action(m.ID, "open", 0, nil)
	if _, err := x.PlaceOrder(a, OrderReq{MarketID: m.ID, Side: Buy, Price: 40, Qty: 16}); err == nil {
		t.Fatal("16 lots should be refused")
	}
	if _, err := x.PlaceOrder(a, OrderReq{MarketID: m.ID, Side: Buy, Price: 40, Qty: 9}); err != nil {
		t.Fatal(err)
	}
	if _, err := x.PlaceOrder(a, OrderReq{MarketID: m.ID, Side: Buy, Price: 41, Qty: 7}); err == nil {
		t.Fatal("9 resting + 7 should be refused")
	}
	if _, err := x.PlaceOrder(b, OrderReq{MarketID: m.ID, Side: Sell, Price: 40, Qty: 9}); err != nil {
		t.Fatal(err)
	}
	if _, err := x.PlaceOrder(a, OrderReq{MarketID: m.ID, Side: Sell, Price: 90, Qty: 16}); err == nil {
		t.Fatal("long 9 still can't have more than 15 open on a side")
	}
	if _, err := x.PlaceOrder(a, OrderReq{MarketID: m.ID, Side: Sell, Price: 90, Qty: 15}); err != nil {
		t.Fatal("long 9 can sell 15:", err)
	}
	if _, err := x.PlaceOrder(a, OrderReq{MarketID: m.ID, Side: Buy, Price: 30, Qty: 7}); err == nil {
		t.Fatal("long 9 can buy at most 6 more")
	}
	if _, err := x.PlaceOrder(a, OrderReq{MarketID: m.ID, Side: Buy, Price: 30, Qty: 6}); err != nil {
		t.Fatal(err)
	}
}

func TestTickCapAndEdit(t *testing.T) {
	x, _, _, _, alice, _ := setup(t)
	if _, err := x.Propose(alice, MarketSpec{Question: "How many?", Kind: Numeric, Tick: 20_00}); err == nil {
		t.Fatal("tick over cap should fail")
	}
	m, err := x.Propose(alice, MarketSpec{Question: "How many?", Kind: Numeric, Tick: 100})
	if err != nil {
		t.Fatal(err)
	}
	order(t, x, alice, m, Buy, 300, 1, false)
	if err := x.Edit(m.ID, m.Question, "", 0, 200); err == nil {
		t.Fatal("off-tick resting order should block")
	}
	if err := x.Edit(m.ID, m.Question, "", 0, 50); err != nil || m.Tick != 50 {
		t.Fatalf("finer tick: %v %d", err, m.Tick)
	}
	n, _ := x.Propose(alice, MarketSpec{Question: "How many rides?", Kind: Numeric, Tick: 100})
	if err := x.Edit(n.ID, n.Question, "", 0, 50_00); err != nil || n.Tick != 50_00 {
		t.Fatalf("admin tick over the proposal cap: %v %d", err, n.Tick)
	}
	bob := x.byName["bob_b"].ID
	if _, err := x.RequestQuote(alice, RFQReq{To: bob, MarketID: n.ID, Tick: 50_00, Qty: 1}); err != nil {
		t.Fatalf("rfq at the market's tick: %v", err)
	}
	if _, err := x.RequestQuote(alice, RFQReq{To: bob, Question: "Custom one?", Kind: Numeric, Tick: 50_00, Qty: 1}); err == nil {
		t.Fatal("custom rfq tick over cap should fail")
	}
}

func TestLogin(t *testing.T) {
	x := New(nil, nil)
	for _, n := range []string{"jane", "jane smith", "_smith", "jane_", "a_b_c", "jane_sm1th"} {
		if _, _, err := x.Login(n, "1234", "t"); err == nil {
			t.Fatalf("%q should be refused", n)
		}
	}
	if _, _, err := x.Login("jane_smith", "12", "t"); err == nil {
		t.Fatal("short PIN should be refused")
	}
	u, created, err := x.Login("Jane_Smith", "1234", "t1")
	if err != nil || !created || u.Name != "jane_smith" {
		t.Fatal(u, created, err)
	}
	if _, _, err := x.Login("jane_smith", "9999", "t2"); err == nil {
		t.Fatal("wrong PIN should be refused")
	}
	if _, created, err := x.Login("jane_smith", "1234", "t3"); err != nil || created {
		t.Fatal(created, err)
	}
}

func TestUnboundedAndQuotes(t *testing.T) {
	x, _, _, _, alice, _ := setup(t)
	m, err := x.Propose(alice, MarketSpec{Question: "How many?", Kind: Numeric, Tick: 100})
	if err != nil {
		t.Fatal(err)
	}
	order(t, x, alice, m, Buy, 500_00, 1, false)
	order(t, x, alice, m, Sell, 900_00, 1, false)
	qs := x.Detail(m).Quotes
	if n := len(qs); n != 2 || *qs[1].Bid != 500_00 || *qs[1].Ask != 900_00 {
		t.Fatalf("quotes: %+v", qs)
	}
	if err := x.Action(m.ID, "settle", 1234_00, nil); err != nil {
		t.Fatal(err)
	}
}

func TestQuote(t *testing.T) {
	x, _, m, _, a, b := setup(t)
	order(t, x, a, m, Buy, 30, 1, false)
	r, err := x.Quote(a, QuoteReq{MarketID: m.ID, Theo: 50, Spread: 5, Qty: 12})
	if err != nil || r.Bid != 47 || r.Ask != 53 || r.Pulled != 1 || len(m.Bids) != 1 || len(m.Asks) != 1 {
		t.Fatalf("quote: %+v %v", r, err)
	}
	order(t, x, b, m, Sell, 47, 12, false)
	// Long 12: at most 3 a side now.
	if _, err := x.Quote(a, QuoteReq{MarketID: m.ID, Theo: 50, Spread: 4, Qty: 4}); err == nil {
		t.Fatal("quote over position limit should fail")
	}
	if r, err = x.Quote(a, QuoteReq{MarketID: m.ID, Theo: 99, Spread: 10, Qty: 3}); err != nil || r.Ask != 100 || r.Bid != 94 {
		t.Fatalf("clamp: %+v %v", r, err)
	}
}

func TestResolutionVote(t *testing.T) {
	x, _, m, _, a, b := setup(t)
	if err := x.ProposeResolution(a, m.ID, 50); err == nil {
		t.Fatal("binary must be YES/NO")
	}
	if err := x.ProposeResolution(a, m.ID, 100); err != nil {
		t.Fatal(err)
	}
	if err := x.ProposeResolution(b, m.ID, 0); err == nil {
		t.Fatal("only one vote at a time")
	}
	ids := []int64{b}
	for i := range 5 {
		u, _, _ := x.Login("user_"+string(rune('a'+i)), "1234", "t")
		ids = append(ids, u.ID)
	}
	x.VoteResolution(b, m.ID, false) // dispute, then switch
	x.VoteResolution(b, m.ID, true)
	if r := m.Resolutions[0]; len(r.Affirm) != 2 || len(r.Dispute) != 0 {
		t.Fatalf("switch vote: %+v", r)
	}
	for _, id := range ids[1:4] {
		x.VoteResolution(id, m.ID, true)
	}
	if m.Status != Settled || *m.Settle != 100 || m.Resolutions[0].Status != ResAffirmed {
		t.Fatalf("should settle YES: %v %+v", m.Status, m.Resolutions[0])
	}
}

func TestChat(t *testing.T) {
	x, _, m, _, a, _ := setup(t)
	if err := x.Say(a, m.ID, "  "); err == nil {
		t.Fatal("empty message should fail")
	}
	if err := x.Say(a, m.ID, " hi all "); err != nil {
		t.Fatal(err)
	}
	if c := x.ChatFeed(); len(c) != 1 || c[0].Text != "hi all" {
		t.Fatalf("chat: %+v", c)
	}
	cid := x.ChatFeed()[0].ID
	if err := x.ReactTo(a, cid, "🔥"); err != nil {
		t.Fatal(err)
	}
	if r := x.ChatFeed()[0].Reacts; len(r) != 1 || len(r[0].Names) != 1 {
		t.Fatalf("react: %+v", r)
	}
	x.ReactTo(a, cid, "🔥") // toggles off
	if r := x.ChatFeed()[0].Reacts; len(r) != 0 {
		t.Fatalf("unreact: %+v", r)
	}
	if x.ReactTo(a, cid, "x") == nil {
		t.Fatal("unknown emoji should fail")
	}
}

func TestLinkedSettle(t *testing.T) {
	x, _, _, _, a, _ := setup(t)
	x.SeedLectures(time.UTC)
	by := map[string]*Market{}
	for _, m := range x.st.Markets {
		if s := x.series[m.SeriesID]; s != nil && s.Name == "Morning lecture" {
			by[m.Question] = m
		}
	}
	q, over, call, put := by["Number of questions"], by["More than 35 questions?"], by["Questions call, strike 40"], by["Questions put, strike 30"]
	if over.Of != q.ID || call.Of != q.ID || put.Of != q.ID || by["Number of slides"] != nil {
		t.Fatal("links missing")
	}
	if err := x.ProposeResolution(a, over.ID, 100); err == nil {
		t.Fatal("linked market should point to its count market")
	}
	if err := x.Action(q.ID, "settle", 42_00, nil); err != nil {
		t.Fatal(err)
	}
	if *over.Settle != 100 || *call.Settle != 2_00 || *put.Settle != 0 {
		t.Fatalf("cascade: %d %d %d", *over.Settle, *call.Settle, *put.Settle)
	}
	x.Action(q.ID, "settle", 35_00, nil) // re-settle flows through
	if *over.Settle != 0 || *call.Settle != 0 || *put.Settle != 0 {
		t.Fatalf("re-settle: %d %d %d", *over.Settle, *call.Settle, *put.Settle)
	}
}

func TestAnon(t *testing.T) {
	x, _, m, _, a, b := setup(t)
	order(t, x, a, m, Sell, 60, 2, false)
	order(t, x, b, m, Buy, 60, 2, false)
	if err := x.SetAnon(a, true); err != nil {
		t.Fatal(err)
	}
	al := x.users[a].Alias
	d := x.Detail(m)
	if al == "" || d.Trades[0].Seller != al || x.Summary(m).Proposer != al || x.MeView(a).Name != al {
		t.Fatalf("alias not shown: %q %+v", al, d.Trades[0])
	}
	found := false
	for _, r := range x.Leaderboard() {
		if r.ID == a || r.Name == "alice_a" {
			t.Fatal("anon user's identity on leaderboard")
		}
		found = found || (r.Name == al && r.Anon && r.ID == 0)
	}
	if !found {
		t.Fatal("anon user missing from leaderboard")
	}
	if x.Trader(a, false, false) != nil || x.Trader(a, true, false) == nil || x.TradesCSV()[1][6] != "alice_a" {
		t.Fatal("trader view / csv wrong")
	}
	x.SetAnon(a, false)
	if x.Detail(m).Trades[0].Seller != "alice_a" || len(x.Leaderboard()) != 2 {
		t.Fatal("not restored")
	}
}

func TestRFQ(t *testing.T) {
	x, now, m, _, a, b := setup(t)
	if _, err := x.RequestQuote(a, RFQReq{To: a, MarketID: m.ID, Tick: 5, Qty: 3}); err == nil {
		t.Fatal("can't ask yourself")
	}
	r, err := x.RequestQuote(a, RFQReq{To: b, MarketID: m.ID, Tick: 5, Qty: 3, Text: "size?"})
	if err != nil {
		t.Fatal(err)
	}
	if x.AnswerRFQ(b, r.ID, 42, 50, false) == nil || x.AnswerRFQ(a, r.ID, 40, 50, false) == nil {
		t.Fatal("off-tick price or wrong trader should fail")
	}
	if err := x.AnswerRFQ(b, r.ID, 40, 50, false); err != nil {
		t.Fatal(err)
	}
	if err := x.TradeRFQ(a, r.ID, Buy); err != nil {
		t.Fatal(err)
	}
	if p := x.rpos[pkey{a, m.ID}]; p == nil || p.Qty != 3 || r.Status != RFQDone || x.pos[pkey{a, m.ID}] != nil || x.volume[m.ID] != 0 {
		t.Fatalf("trade: %+v %s", p, r.Status)
	}
	// Custom question: becomes a market when it trades; expires after 2 minutes.
	c, _ := x.RequestQuote(a, RFQReq{To: b, Question: "Goals in the final?", Kind: Numeric, Tick: 50, Qty: 2})
	x.AnswerRFQ(b, c.ID, 2_00, 3_00, false)
	if err := x.TradeRFQ(a, c.ID, Sell); err != nil || x.markets[c.TradeMarket].Question != "Goals in the final?" || x.rpos[pkey{b, c.TradeMarket}].Qty != 2 {
		t.Fatalf("custom: %v", err)
	}
	e, _ := x.RequestQuote(a, RFQReq{To: b, MarketID: m.ID, Tick: 1, Qty: 1})
	*now = now.Add(RFQLife)
	x.Tick()
	if e.Status != RFQExpired || x.AnswerRFQ(b, e.ID, 1, 2, false) == nil {
		t.Fatal("should expire")
	}
	if me := x.MeView(a); len(me.RFQs) != 3 || len(me.RFQTrades) != 2 || me.PnL != 0 || len(me.Positions) != 0 {
		t.Fatal("me view should list them")
	}
}

func TestRFQOffer(t *testing.T) {
	x, _, m, _, a, b := setup(t)
	r, err := x.RequestQuote(a, RFQReq{To: b, MarketID: m.ID, Tick: 1, Qty: 2, Offer: true, Bid: 40, Ask: 45, Mins: 60})
	if err != nil || r.Status != RFQQuoted {
		t.Fatal(err)
	}
	if x.TradeRFQ(a, r.ID, Buy) == nil {
		t.Fatal("the sender can't trade on their own price")
	}
	if err := x.TradeRFQ(b, r.ID, Sell); err != nil {
		t.Fatal(err)
	}
	if x.rpos[pkey{b, m.ID}].Qty != -2 || x.rpos[pkey{a, m.ID}].Qty != 2 || len(x.Drain().Notes) == 0 {
		t.Fatal("offer trade wrong")
	}
	if len(x.Trader(a, false, false).Trades) != 0 || len(x.Trader(a, false, true).Trades) != 1 {
		t.Fatal("rfq trades should be private")
	}
}

func TestBotOrders(t *testing.T) {
	x, _, m, _, a, b := setup(t)
	x.Drain()
	r := order(t, x, a, m, Sell, 60, 5, false)
	// Post-only that would trade is refused; IOC fills what it can and rests nothing.
	if _, err := x.PlaceOrder(b, OrderReq{MarketID: m.ID, Side: Buy, Price: 60, Qty: 1, PostOnly: true}); err == nil {
		t.Fatal("post-only should be refused")
	}
	ioc, err := x.PlaceOrder(b, OrderReq{MarketID: m.ID, Side: Buy, Price: 60, Qty: 7, TIF: "IOC", ClientID: "c1"})
	if err != nil || ioc.Filled != 5 || ioc.Remaining != 0 || len(m.Bids) != 0 {
		t.Fatalf("ioc: %+v %v bids=%d", ioc, err, len(m.Bids))
	}
	d := x.Drain()
	if len(d.Fills) != 2 || len(d.Trades) != 1 || d.Fills[0].ClientID != "c1" || !d.Fills[0].Taker || d.Fills[1].OrderID != r.OrderID {
		t.Fatalf("fills: %+v", d.Fills)
	}
	if fs := x.FillsSince(b, 0); len(fs) != 1 || fs[0].Side != Buy || !fs[0].Taker || fs[0].Qty != 5 {
		t.Fatalf("catch-up: %+v", fs)
	}
	if fs := x.FillsSince(b, d.Fills[0].Seq); len(fs) != 0 {
		t.Fatalf("since: %+v", fs)
	}
	// Replace: shrinking in place keeps the id; a new price gets a new id;
	// a refused replace leaves the old order alone.
	r = order(t, x, a, m, Buy, 40, 5, false)
	if res, err := x.Replace(a, r.OrderID, 40, 3, nil, ""); err != nil || res.OrderID != r.OrderID || m.Bids[0].Remaining != 3 {
		t.Fatalf("amend: %+v %v", res, err)
	}
	res, err := x.Replace(a, r.OrderID, 45, 4, nil, "")
	if err != nil || res.OrderID == r.OrderID || len(m.Bids) != 1 || m.Bids[0].Price != 45 {
		t.Fatalf("replace: %+v %v", res, err)
	}
	if _, err := x.Replace(a, res.OrderID, 45, 99, nil, ""); err == nil || len(m.Bids) != 1 || m.Bids[0].ID != res.OrderID || m.Bids[0].Remaining != 4 {
		t.Fatal("failed replace should keep the old order")
	}
}

func TestMult(t *testing.T) {
	x, _, _, _, a, b := setup(t)
	m, _ := x.Propose(a, MarketSpec{Question: "What rating?", Kind: Numeric, Max: 500_00, Tick: 1_00})
	m.Mult = 100
	if s := FmtPrice(m, 492_00); s != "4.92" || x.Summary(m).Mult != 100 {
		t.Fatalf("price shown as %s", s)
	}
	order(t, x, a, m, Sell, 490_00, 1, false)
	order(t, x, b, m, Buy, 490_00, 1, false)
	x.Action(m.ID, "settle", 492_00, nil)
	if pnl := x.MeView(b).PnL; pnl != 2_00 { // 0.02 x $100
		t.Fatalf("pnl %v", pnl)
	}
}

func TestEqualWeighted(t *testing.T) {
	x, _, small, _, a, b := setup(t)
	small2, _ := x.Propose(a, MarketSpec{Question: "Will it snow?", Kind: Binary})
	big, _ := x.Propose(a, MarketSpec{Question: "How many?", Kind: Numeric, Tick: 1_00})
	for _, m := range []*Market{small, small2} { // alice makes a little on two markets
		order(t, x, b, m, Buy, 60, 1, false)
		order(t, x, a, m, Sell, 60, 1, false)
		x.Action(m.ID, "settle", 0, nil)
	}
	order(t, x, a, big, Sell, 10_00, 5, false) // and loses a lot on one
	order(t, x, b, big, Buy, 10_00, 5, false)
	open, _ := x.Propose(a, MarketSpec{Question: "Still open?", Kind: Binary})
	x.Action(big.ID, "settle", 900_00, nil)
	order(t, x, b, open, Buy, 60, 1, false) // alice is down on an open market: not counted yet
	order(t, x, a, open, Sell, 60, 1, false)
	order(t, x, b, open, Buy, 80, 1, false)
	order(t, x, a, open, Sell, 90, 1, false)
	lb := x.Leaderboard()
	if lb[0].ID != a || lb[0].PnL >= 0 || lb[0].Equal != EqualPot || lb[1].Equal != -EqualPot {
		t.Fatalf("%+v", lb)
	}
}

func TestNews(t *testing.T) {
	x, _, m, admin, a, b := setup(t)
	x.Drain()
	if x.PostNews(admin, "  ", 0) == nil || x.PostNews(admin, "hi", 999) == nil {
		t.Fatal("empty news or an unknown market should be refused")
	}
	if err := x.PostNews(admin, "First", 0); err != nil {
		t.Fatal(err)
	}
	if err := x.PostNews(admin, "Second", m.ID); err != nil {
		t.Fatal(err)
	}
	f, d := x.NewsFeed(), x.Drain()
	if len(f) != 2 || f[0].Text != "Second" || !d.News || len(d.Notes) != 4 {
		t.Fatalf("feed %+v, notes %d", f, len(d.Notes))
	}
	last := func(uid int64) *Notice { ns := x.MeView(uid).Notices; return ns[len(ns)-1] }
	if n := last(a); !n.News || n.MarketID != m.ID || len(x.MeView(admin).Notices) != 0 {
		t.Fatalf("notice %+v", n)
	}
	if err := x.DeleteNews(admin, f[0].ID); err != nil || len(x.NewsFeed()) != 1 || last(a).Text != "First" {
		t.Fatalf("delete: %v", err)
	}
	// A trader can post only as a reporter, with or without a market.
	if x.PostNews(b, "Mine", 0) == nil {
		t.Fatal("ordinary traders can't post")
	}
	x.users[b].Reporter = true
	if err := x.PostNews(b, "Mine", 0); err != nil {
		t.Fatal(err)
	}
	f = x.NewsFeed()
	if f[0].By != "bob_b" || f[1].By != "" || last(a).Text != "Mine" || last(b).Text != "First" {
		t.Fatalf("reporter news: %+v", f)
	}
	if x.DeleteNews(b, f[1].ID) == nil || x.DeleteNews(a, f[0].ID) == nil || x.DeleteNews(b, f[0].ID) != nil {
		t.Fatal("reporters delete their own news only")
	}
}

func TestBoundedNumeric(t *testing.T) {
	x, _, _, _, a, b := setup(t)
	if _, err := x.Propose(a, MarketSpec{Question: "Rating off tick?", Kind: Numeric, Max: 5_01, Tick: 10}); err == nil {
		t.Fatal("bounds off the tick should be refused")
	}
	m, err := x.Propose(a, MarketSpec{Question: "What rating?", Kind: Numeric, Max: 5_00, Tick: 1})
	if err != nil || m.Min != 0 || m.Max != 5_00 {
		t.Fatalf("propose: %v %+v", err, m)
	}
	for _, p := range []int64{-1, 5_01} {
		if _, err := x.PlaceOrder(a, OrderReq{MarketID: m.ID, Side: Buy, Price: p, Qty: 1}); err == nil {
			t.Fatalf("price %d should be refused", p)
		}
		if err := x.ProposeResolution(a, m.ID, p); err == nil {
			t.Fatalf("result %d should be refused", p)
		}
	}
	order(t, x, a, m, Buy, 0, 1, false)
	if q, err := x.Quote(b, QuoteReq{MarketID: m.ID, Theo: 4_95, Spread: 20, Qty: 1}); err != nil || q.Bid != 4_85 || q.Ask != 5_00 {
		t.Fatalf("quote should be clamped: %v %+v", err, q)
	}
	if err := x.ProposeResolution(a, m.ID, 4_87); err != nil {
		t.Fatal(err)
	}
}

func TestSettleAlone(t *testing.T) {
	x, _, m, _, a, b := setup(t)
	if x.SettleAlone(a, m.ID, 100) == nil {
		t.Fatal("needs the Settler flag")
	}
	x.users[a].Settler = true
	if x.SettleAlone(a, m.ID, 50) == nil || len(m.Resolutions) != 0 {
		t.Fatal("binary must be YES/NO")
	}
	x.ProposeResolution(b, m.ID, 0)
	if err := x.SettleAlone(a, m.ID, 100); err != nil {
		t.Fatal(err)
	}
	if m.Status != Settled || *m.Settle != 100 || m.Resolutions[0].Status != ResVoid || m.Resolutions[1].Status != ResAffirmed {
		t.Fatalf("settle: %v %+v", m.Status, m.Resolutions)
	}
	if x.SettleAlone(a, m.ID, 0) == nil {
		t.Fatal("re-settling is for the admin")
	}
}

// A spread market trades and settles below zero, and its legs reach the views.
func TestSpreadNegative(t *testing.T) {
	x, _, _, _, a, b := setup(t)
	m, err := x.Propose(a, MarketSpec{Question: "Owen minus Pat", Kind: Numeric, Tick: 100})
	if err != nil {
		t.Fatal(err)
	}
	m.Legs = []Leg{{1, "Owen"}, {2, "Pat"}}
	if _, err := x.PlaceOrder(a, OrderReq{MarketID: m.ID, Side: Buy, Price: -5_00, Qty: 1}); err != nil {
		t.Fatal(err)
	}
	if r, err := x.PlaceOrder(b, OrderReq{MarketID: m.ID, Side: Sell, Price: -5_00, Qty: 1}); err != nil || r.Filled != 1 {
		t.Fatal(r, err)
	}
	if err := x.Action(m.ID, "settle", -12_00, nil); err != nil {
		t.Fatal(err)
	}
	if s := x.Summary(m); *s.Settle != -12_00 || len(s.Legs) != 2 {
		t.Fatal(s)
	}
}

func TestStraddle(t *testing.T) {
	x, _, _, _, a, _ := setup(t)
	var admin int64
	for id, u := range x.users {
		if u.Admin {
			admin = id
		}
	}
	base, err := x.Propose(a, MarketSpec{Question: "A score", Kind: Numeric, Tick: 100})
	if err != nil {
		t.Fatal(err)
	}
	sp := MarketSpec{Question: "Score straddle", Kind: Straddle, Tick: 1000, Strike: 350_000, Mult: 10, Of: base.ID}
	if _, err := x.Propose(a, sp); err == nil {
		t.Fatal("traders can't create straddles")
	}
	s, err := x.Propose(admin, sp)
	if err != nil {
		t.Fatal(err)
	}
	if x.Counted(base) {
		t.Fatal("a straddle shouldn't give its market a counter")
	}
	for result, want := range map[int64]int64{340_00: 10_000, 372_00: 22_000, 350_00: 0} {
		if err := x.Action(base.ID, "settle", result, nil); err != nil || s.Settle == nil || *s.Settle != want {
			t.Fatalf("result %d: settle %v, want %d (%v)", result, s.Settle, want, err)
		}
	}
}

func TestProposeMultiplier(t *testing.T) {
	x, _, _, _, a, _ := setup(t)
	u := x.users[a]
	// A count quoted in 1s at $15 each; a call struck at 40 (× 15) on it.
	m, err := x.Propose(u.ID, MarketSpec{Question: "How many?", Kind: Numeric, Tick: 15_00, Mult: 15})
	if err != nil || m.Mult != 15 || FmtPrice(m, 40*15_00) != "40" {
		t.Fatalf("number: %+v %v", m, err)
	}
	c, err := x.Propose(u.ID, MarketSpec{Question: "How many, call?", Kind: Call, Tick: 15_00, Strike: 40 * 15_00, Mult: 15})
	if err != nil {
		t.Fatal(err)
	}
	if err := x.Action(c.ID, "settle", 42*15_00, nil); err != nil || *c.Settle != 30_00 {
		t.Fatalf("call settled at %v, %v; want 3000", c.Settle, err)
	}
	if b, err := x.Propose(u.ID, MarketSpec{Question: "Will it rain?", Kind: Binary, Mult: 5}); err != nil || b.Mult != 0 {
		t.Fatalf("a Yes/No market has no multiplier: %+v %v", b, err)
	}
	for _, sp := range []MarketSpec{
		{Tick: 100, Mult: -1}, {Tick: 101_00, Mult: 101}, // multiplier out of range
		{Tick: 22_00, Mult: 2},   // quoted tick 11
		{Tick: 200_00, Mult: 50}, // a $200 tick
		{Tick: 1, Mult: 10},      // quoted tick 0.001
	} {
		sp.Question, sp.Kind = "How many?", Numeric
		if _, err := x.Propose(u.ID, sp); err == nil {
			t.Errorf("accepted %+v", sp)
		}
	}
}

func TestSetMult(t *testing.T) {
	x, _, _, _, a, b := setup(t)
	m, _ := x.Propose(a, MarketSpec{Question: "How many?", Kind: Numeric, Tick: 1_00})
	call, _ := x.Propose(a, MarketSpec{Question: "How many, call?", Kind: Call, Tick: 1_00, Strike: 40_00})
	over, _ := x.Propose(a, MarketSpec{Question: "More than 35?", Kind: Binary})
	call.Of, over.Of, over.Over = m.ID, m.ID, 35_00
	order(t, x, a, m, Buy, 40_00, 2, false)
	order(t, x, b, m, Sell, 40_00, 1, false)
	if x.SetMult(b, m.ID, 15) == nil {
		t.Fatal("needs the Settler flag")
	}
	x.users[b].Settler = true
	if x.SetMult(b, m.ID, 101) == nil || x.SetMult(b, over.ID, 2) == nil {
		t.Fatal("out of range, or Yes/No, should be refused")
	}
	if err := x.SetMult(b, m.ID, 15); err != nil {
		t.Fatal(err)
	}
	p := x.pos[pkey{a, m.ID}]
	if m.Tick != 15_00 || m.Bids[0].Price != 600_00 || m.Bids[0].Remaining != 1 || x.last[m.ID] != 600_00 ||
		x.volume[m.ID] != 1 || p.Qty != 1 || p.Cash != -600_00 || p.Avg != 600_00 || FmtPrice(m, m.Bids[0].Price) != "40" {
		t.Fatalf("x15: %+v bid %+v pos %+v", m, m.Bids[0], p)
	}
	if x.CheckMult(m.ID, 1) == nil || x.CheckMult(m.ID, 15) != nil || x.CheckMult(m.ID, 0) != nil {
		t.Fatal("only a stale multiplier should be refused")
	}
	if err := x.SetMult(b, m.ID, 1); err != nil || m.Mult != 0 || m.Tick != 1_00 || m.Bids[0].Price != 40_00 || x.pos[pkey{a, m.ID}].Cash != -40_00 {
		t.Fatalf("back to x1: %v %+v", err, m)
	}
	// Linked markets settle from the same result whatever each one's multiplier.
	if x.SetMult(b, m.ID, 15) != nil || x.SetMult(b, call.ID, 2) != nil {
		t.Fatal("rescale")
	}
	if err := x.Action(m.ID, "settle", 30*15_00, nil); err != nil || *over.Settle != 0 || *call.Settle != 0 {
		t.Fatalf("30: %v over=%d call=%d", err, *over.Settle, *call.Settle)
	}
	if err := x.Action(m.ID, "settle", 42*15_00, nil); err != nil || *over.Settle != 100 || *call.Settle != 4_00 {
		t.Fatalf("42: %v over=%d call=%d", err, *over.Settle, *call.Settle)
	}
	if x.SetMult(b, m.ID, 2) == nil {
		t.Fatal("a settled market's multiplier is fixed")
	}
}

func TestMask(t *testing.T) {
	x, _, _, admin, a, b := setup(t)
	m, _ := x.Propose(a, MarketSpec{Question: "Secret number?", Kind: Numeric, Tick: 1})
	order(t, x, a, m, Sell, 7_77, 3, false)
	order(t, x, b, m, Buy, 7_77, 3, false)
	if x.Action(m.ID, "mask", 0, nil) == nil {
		t.Fatal("a live market can't be masked")
	}
	x.Action(m.ID, "settle", 9_99, nil)
	total := x.MeView(b).PnL
	if err := x.Action(m.ID, "mask", 0, nil); err != nil {
		t.Fatal(err)
	}
	me := x.MeView(b)
	if me.PnL != total || me.MaskedPnL != total {
		t.Fatalf("totals should stay right: %v %v", me.PnL, me.MaskedPnL)
	}
	for name, v := range map[string]any{"summary": x.Summary(m), "detail": x.Detail(m), "book": x.Book(m), "positions": me.Positions,
		"trader": x.Trader(b, false, false), "bot": x.BotMe(b), "fills": x.FillsSince(b, 0)} {
		j, err := json.Marshal(v)
		if s := string(j); err != nil || !strings.Contains(s, `"***"`) || strings.Contains(s, "777") || strings.Contains(s, "999") || strings.Contains(s, "2331") || strings.Contains(s, "666") {
			t.Errorf("%s: %v %s", name, err, s)
		}
	}
	x.PostNews(admin, "In 2018 we made 12 M in 3 days, worst -40k, best $3.5M+", 0)
	x.MaskNews(x.st.News[0].ID, true)
	want := "In 2018 we made $*** in 3 days, worst $***, best $***"
	ns := x.MeView(b).Notices
	if x.NewsFeed()[0].Text != want || ns[len(ns)-1].Text != want {
		t.Fatal(x.NewsFeed()[0].Text)
	}
}

// An archived market's chart ends when its result was proposed; masked, only its shape is sent.
func TestArchivedChart(t *testing.T) {
	x, _, _, _, a, b := setup(t)
	at := time.UnixMilli(1_000_000)
	x.Now = func() time.Time { return at }
	m, _ := x.Propose(a, MarketSpec{Question: "How many?", Kind: Numeric, Tick: 1})
	trade := func(p int64) {
		at = at.Add(time.Second)
		order(t, x, a, m, Sell, p, 1, false)
		order(t, x, b, m, Buy, p, 1, false)
	}
	trade(40_00)
	trade(60_00)
	at = at.Add(time.Second)
	x.ProposeResolution(a, m.ID, 60_00)
	end := at.UnixMilli()
	trade(90_00)
	if d := x.Detail(m); d.ChartEnd != 0 || len(d.Chart) != 3 {
		t.Fatalf("live: %+v", d)
	}
	x.Action(m.ID, "accept", 0, nil)
	if d := x.Detail(m); d.ChartEnd != end {
		t.Fatalf("end %d, want %d", d.ChartEnd, end)
	}
	real := *x.st.Quotes[m.ID][0].Ask
	x.Action(m.ID, "mask", 0, nil)
	d := x.Detail(m)
	if len(d.Chart) != 2 || d.Chart[0][1] != 0 || d.Chart[1][1] != 1000 || *d.Quotes[0].Ask != 0 {
		t.Fatalf("masked: %+v", d)
	}
	if real != 40_00 || *x.st.Quotes[m.ID][0].Ask != real {
		t.Fatal("masking changed the stored quotes")
	}
}
