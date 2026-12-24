package engine

import "testing"

// spreadSetup makes open markets A, B and S = A - B, plus a third trader.
func spreadSetup(t *testing.T) (x *Exchange, a, b, s *Market, u, v, w int64) {
	x, _, _, w, u, v = setup(t)
	mk := func(q string) *Market {
		m, err := x.Propose(u, MarketSpec{Question: q, Kind: Numeric, Tick: 100})
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	a, b, s = mk("Leg one count"), mk("Leg two count"), mk("One minus two")
	s.Legs = []Leg{{a.ID, "A"}, {b.ID, "B"}}
	return
}

func qty(x *Exchange, u int64, m *Market) int64 { return x.position(u, m.ID).Qty }

func flat(t *testing.T, x *Exchange) {
	t.Helper()
	sum := map[int64][2]int64{}
	for k, p := range x.pos {
		sum[k.mid] = [2]int64{sum[k.mid][0] + p.Qty, sum[k.mid][1] + p.Cash}
	}
	for m, v := range sum {
		if v != [2]int64{} {
			t.Fatalf("market %d doesn't net out: %v", m, v)
		}
	}
	for id, o := range x.orders {
		if o.Remaining <= 0 || o.ID != id {
			t.Fatalf("dead order on the book: %+v", o)
		}
	}
}

// An incoming spread order takes implied liquidity, capped by the thinner leg.
func TestImpliedIn(t *testing.T) {
	x, a, b, s, u, v, w := spreadSetup(t)
	order(t, x, u, a, Sell, 150_00, 5, false)
	order(t, x, u, b, Buy, 160_00, 3, false)
	d := x.Detail(s)
	if len(d.ImpliedAsks) != 1 || d.ImpliedAsks[0] != (Level{-10_00, 3}) || len(d.ImpliedBids) != 0 || *x.Summary(s).Ask != -10_00 {
		t.Fatalf("implied book: %+v %+v", d.ImpliedBids, d.ImpliedAsks)
	}
	// A real order at a worse price trades after the implied one.
	order(t, x, w, s, Sell, -9_00, 1, false)
	r := order(t, x, v, s, Buy, -5_00, 6, false)
	if r.Filled != 4 || r.Implied != 3 || r.Remaining != 2 {
		t.Fatalf("%+v", r)
	}
	if qty(x, v, a) != 3 || qty(x, v, b) != -3 || qty(x, v, s) != 1 || a.Asks[0].Remaining != 2 || len(b.Bids) != 0 {
		t.Fatal("wrong positions or books")
	}
	flat(t, x)
}

// At the same price a real order goes first.
func TestImpliedPriority(t *testing.T) {
	x, a, b, s, u, v, w := spreadSetup(t)
	order(t, x, u, a, Sell, 20_00, 1, false)
	order(t, x, u, b, Buy, 10_00, 1, false)
	order(t, x, w, s, Sell, 10_00, 1, false)
	if r := order(t, x, v, s, Buy, 10_00, 1, false); r.Filled != 1 || r.Implied != 0 || qty(x, v, s) != 1 {
		t.Fatalf("%+v", r)
	}
}

// A new leg order can bring a resting spread order into reach, and gets the
// price improvement.
func TestImpliedFromLeg(t *testing.T) {
	x, a, b, s, u, v, w := spreadSetup(t)
	order(t, x, v, s, Buy, 30_00, 2, false)
	order(t, x, u, b, Buy, 75_00, 2, false)
	if _, err := x.PlaceOrder(w, OrderReq{MarketID: a.ID, Side: Sell, Price: 100_00, Qty: 1, PostOnly: true}); err == nil {
		t.Fatal("post-only should be refused")
	}
	r := order(t, x, w, a, Sell, 100_00, 1, false)
	if r.Filled != 1 || x.last[a.ID] != 105_00 || x.last[b.ID] != 75_00 || qty(x, v, a) != 1 || qty(x, v, b) != -1 || s.Bids[0].Remaining != 1 {
		t.Fatalf("%+v a=%d b=%d", r, x.last[a.ID], x.last[b.ID])
	}
	flat(t, x)
	// The other leg and the other side: a spread seller buys leg two from w.
	order(t, x, v, s, Buy, 20_00, 1, false)
	x.CancelAll(v, 0, "", nil)
	x.CancelAll(u, 0, "", nil)
	order(t, x, v, s, Sell, 10_00, 1, false)
	order(t, x, u, a, Buy, 50_00, 1, false)
	r = order(t, x, w, b, Sell, 35_00, 2, false)
	if r.Filled != 1 || r.Remaining != 1 || x.last[b.ID] != 40_00 || qty(x, v, a) != 0 || qty(x, v, b) != 0 || len(s.Asks) != 0 {
		t.Fatalf("%+v b=%d", r, x.last[b.ID])
	}
	flat(t, x)
}

// No implied trade with yourself, past a leg's limit, or once a leg closes; and
// an IOC leaves nothing behind.
func TestImpliedBlocked(t *testing.T) {
	x, a, b, s, u, v, w := spreadSetup(t)
	order(t, x, u, a, Sell, 20_00, 15, false)
	order(t, x, u, b, Buy, 10_00, 15, false)
	if r := order(t, x, u, s, Buy, 15_00, 1, false); r.Filled != 0 || r.Remaining != 1 {
		t.Fatalf("traded with own legs: %+v", r)
	}
	x.CancelAll(u, s.ID, "", nil)
	order(t, x, w, a, Sell, 19_00, 10, false)
	order(t, x, v, a, Buy, 19_00, 10, false)
	if r := order(t, x, v, s, Buy, 15_00, 8, false); r.Implied != 5 || r.Remaining != 3 {
		t.Fatalf("limit: %+v", r)
	}
	x.CancelAll(v, 0, "", nil)
	r, err := x.PlaceOrder(w, OrderReq{MarketID: s.ID, Side: Buy, Price: 5_00, Qty: 1, TIF: "IOC"})
	if err != nil || r.Remaining != 0 || len(s.Bids) != 0 {
		t.Fatal("IOC left on the book", r, err)
	}
	x.Action(b.ID, "close", 0, nil)
	if d := x.Detail(s); len(d.ImpliedAsks) != 0 {
		t.Fatal("implied prices with a leg closed")
	}
	flat(t, x)
}
