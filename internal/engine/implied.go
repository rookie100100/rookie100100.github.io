package engine

// Implied matching for spread markets (Market.Legs: first leg minus second).
//
// Buying the spread is the same bet as buying the first leg and selling the
// second, so the legs' books imply a book in the spread: implied ask = first
// leg's ask - second leg's bid, implied bid = first leg's bid - second leg's
// ask. A spread order that crosses an implied price trades with the two leg
// orders behind it, both or neither. The trades happen in the legs, so the
// spread trader ends up with a position in each leg, not in the spread.

// legsOf returns a spread's two legs if implied prices work right now: all
// three markets open and worth the same per 1.00.
func (x *Exchange) legsOf(s *Market) (a, b *Market, ok bool) {
	if len(s.Legs) != 2 || s.Status != Open {
		return nil, nil, false
	}
	a, b = x.markets[s.Legs[0].MarketID], x.markets[s.Legs[1].MarketID]
	if a == nil || b == nil || a == b || a.Status != Open || b.Status != Open ||
		max(a.Mult, 1) != max(s.Mult, 1) || max(b.Mult, 1) != max(s.Mult, 1) {
		return nil, nil, false
	}
	return a, b, true
}

// spreadsOf lists the spread markets that have m as a leg.
func (x *Exchange) spreadsOf(m *Market) []*Market {
	var out []*Market
	for _, s := range x.st.Markets {
		for _, l := range s.Legs {
			if l.MarketID == m.ID {
				out = append(out, s)
				break
			}
		}
	}
	return out
}

// implied is the best implied price a spread order on this side could trade
// at, and the two leg orders behind it.
func (x *Exchange) implied(s *Market, side Side) (oa, ob *Order, price int64, ok bool) {
	a, b, ok := x.legsOf(s)
	if !ok {
		return nil, nil, 0, false
	}
	as, bs := opposite(a, side), opposite(b, flip(side))
	if len(as) == 0 || len(bs) == 0 {
		return nil, nil, 0, false
	}
	return as[0], bs[0], as[0].Price - bs[0].Price, true
}

func flip(s Side) Side {
	if s == Buy {
		return Sell
	}
	return Buy
}

// better says whether p is a strictly better price than q to trade at on side s.
func better(s Side, p, q int64) bool {
	if s == Buy {
		return p < q
	}
	return p > q
}

// fillImplied trades spread order o once against the best implied price, if it
// crosses, and returns the quantity (0: nothing to trade, one of the leg orders
// is the trader's own, or it would break their limit in a leg). incoming is the
// leg order that caused the match, if any: like any incoming order it gets the
// price improvement; otherwise the spread order does.
func (x *Exchange) fillImplied(s *Market, o, incoming *Order) int64 {
	oa, ob, price, ok := x.implied(s, o.Side)
	if !ok || !crosses(o, price) || oa.UserID == o.UserID || ob.UserID == o.UserID {
		return 0
	}
	a, b := x.markets[oa.MarketID], x.markets[ob.MarketID]
	qty := min(o.Remaining, oa.Remaining, ob.Remaining, x.room(o.UserID, a, o.Side), x.room(o.UserID, b, flip(o.Side)))
	if qty <= 0 {
		return 0
	}
	pa, pb := oa.Price, ob.Price
	switch incoming {
	case nil:
	case oa:
		pa = o.Price + pb
	case ob:
		pb = pa - o.Price
	}
	// The spread order's half of each leg trade: same id, so its owner's fills
	// point back at the order they placed.
	leg := func(m *Market, side Side, rest *Order, p int64) {
		h := &Order{ID: o.ID, UserID: o.UserID, MarketID: m.ID, Side: side, Remaining: o.Remaining, ClientID: o.ClientID}
		if rest == incoming {
			x.fill(m, rest, h, p, qty, rest.Side)
		} else {
			x.fill(m, h, rest, p, qty, side)
		}
		x.touchMarket(m)
	}
	leg(a, o.Side, oa, pa)
	leg(b, flip(o.Side), ob, pb)
	o.Remaining -= qty
	if o.Remaining == 0 && x.orders[o.ID] == o {
		x.removeOrder(o)
	}
	x.touchMarket(s)
	return qty
}

// crossImplied trades resting spread orders that a new leg order brought into
// reach, best price first.
func (x *Exchange) crossImplied(leg *Market, incoming *Order) {
	for _, s := range x.spreadsOf(leg) {
		for _, side := range []Side{Buy, Sell} {
			book := s.Bids
			if side == Sell {
				book = s.Asks
			}
			for _, o := range append([]*Order{}, book...) {
				for o.Remaining > 0 && x.fillImplied(s, o, incoming) > 0 {
				}
			}
		}
	}
}

// impliedOut is the best price an incoming order on side in m could trade at
// through a resting spread order and the other leg (for post-only).
func (x *Exchange) impliedOut(m *Market, side Side) (best int64, ok bool) {
	for _, s := range x.spreadsOf(m) {
		a, b, live := x.legsOf(s)
		if !live {
			continue
		}
		var so, lo []*Order
		if m == a {
			so, lo = opposite(s, side), opposite(b, side)
		} else {
			so, lo = opposite(s, flip(side)), opposite(a, side)
		}
		if len(so) == 0 || len(lo) == 0 {
			continue
		}
		p := so[0].Price + lo[0].Price
		if m == b {
			p = lo[0].Price - so[0].Price
		}
		if !ok || better(side, p, best) {
			best, ok = p, true
		}
	}
	return best, ok
}

// top is the best bid and ask a market trades at, implied prices included.
func (x *Exchange) top(m *Market) (bid, ask *int64) {
	if len(m.Bids) > 0 {
		bid = ptr(m.Bids[0].Price)
	}
	if len(m.Asks) > 0 {
		ask = ptr(m.Asks[0].Price)
	}
	if _, _, p, ok := x.implied(m, Sell); ok && (bid == nil || p > *bid) {
		bid = ptr(p)
	}
	if _, _, p, ok := x.implied(m, Buy); ok && (ask == nil || p < *ask) {
		ask = ptr(p)
	}
	return bid, ask
}

const maxImplied = 8 // implied price levels shown per side

// impliedLevels is a spread's implied book: what walking both legs' books
// would give, best first.
func (x *Exchange) impliedLevels(s *Market) (bids, asks []Level) {
	a, b, ok := x.legsOf(s)
	if !ok {
		return nil, nil
	}
	walk := func(as, bs []Level) (out []Level) {
		for len(as) > 0 && len(bs) > 0 {
			q, p := min(as[0].Qty, bs[0].Qty), as[0].Price-bs[0].Price
			if n := len(out); n > 0 && out[n-1].Price == p {
				out[n-1].Qty += q
			} else if n == maxImplied {
				break
			} else {
				out = append(out, Level{p, q})
			}
			if as[0].Qty -= q; as[0].Qty == 0 {
				as = as[1:]
			}
			if bs[0].Qty -= q; bs[0].Qty == 0 {
				bs = bs[1:]
			}
		}
		return out
	}
	return walk(levels(a.Bids), levels(b.Asks)), walk(levels(a.Asks), levels(b.Bids))
}
