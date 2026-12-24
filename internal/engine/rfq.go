package engine

import (
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// RFQ is a request for quote sent to one other trader: on a listed market,
// or on a question the requester writes. The requester sets the size and the
// tick. The other trader answers with a bid and an ask; the requester can then
// hit the bid or lift the offer for the full size. It all has to happen within
// RFQLife of the request.
type RFQ struct {
	ID       int64  `json:"id"`
	From     int64  `json:"from"`
	To       int64  `json:"to"`
	MarketID int64  `json:"marketId,omitempty"` // 0: a custom question
	Question string `json:"question,omitempty"` // custom only
	Kind     Kind   `json:"kind"`
	Tick     int64  `json:"tick"`
	Mult     int64  `json:"mult,omitempty"` // the market's
	Qty      int64  `json:"qty"`
	Text     string `json:"text,omitempty"`
	// Offer: the sender priced it up front (sent a price, not a request), so
	// the receiver is the one who trades on it.
	Offer  bool   `json:"offer,omitempty"`
	Bid    *int64 `json:"bid,omitempty"`
	Ask    *int64 `json:"ask,omitempty"`
	Status string `json:"status"`
	// Filled: the taker's side (whoever traded on the quote) and the price; TradeMarket is where the
	// position lives (a custom question becomes a market when it trades).
	Side        Side      `json:"side,omitempty"`
	Price       int64     `json:"price,omitempty"`
	TradeMarket int64     `json:"tradeMarket,omitempty"`
	Created     time.Time `json:"created"`
	Expires     time.Time `json:"expires"`
}

const (
	RFQLife     = 2 * time.Minute
	RFQOpen     = "OPEN"     // waiting for a quote
	RFQQuoted   = "QUOTED"   // quoted, waiting for the requester
	RFQDone     = "DONE"     // traded
	RFQExpired  = "EXPIRED"  // ran out of time
	RFQCanceled = "CANCELED" // pulled by the requester
	RFQDeclined = "DECLINED" // passed on by the other trader
	maxRFQs     = 500        // kept in the state
	maxOpenRFQs = 3          // live requests per requester
	maxRFQText  = 200
)

type RFQReq struct {
	To       int64  `json:"to"`
	MarketID int64  `json:"marketId"`
	Question string `json:"question"`
	Kind     Kind   `json:"kind"`
	Tick     int64  `json:"tick"`
	Qty      int64  `json:"qty"`
	Text     string `json:"text"`
	Mins     int64  `json:"mins"` // how long it stays open (0: RFQLife)
	Offer    bool   `json:"offer"`
	Bid      int64  `json:"bid"`
	Ask      int64  `json:"ask"`
}

// quoter is who prices the request; taker is who can trade on the price.
func (r *RFQ) quoter() int64 {
	if r.Offer {
		return r.From
	}
	return r.To
}
func (r *RFQ) taker() int64 {
	if r.Offer {
		return r.To
	}
	return r.From
}

func (r *RFQ) live() bool { return r.Status == RFQOpen || r.Status == RFQQuoted }

func (x *Exchange) rfq(id int64) *RFQ {
	for _, r := range x.st.RFQs {
		if r.ID == id {
			return r
		}
	}
	return nil
}

func (x *Exchange) touchRFQ(r *RFQ) {
	x.touchUser(r.From)
	x.touchUser(r.To)
}

// RequestQuote sends an RFQ from uid.
func (x *Exchange) RequestQuote(uid int64, q RFQReq) (*RFQ, error) {
	to := x.users[q.To]
	maxTick := int64(MaxTick)
	if m := x.markets[q.MarketID]; m != nil {
		maxTick = max(maxTick, m.Tick) // the admin may have set a coarser one
	}
	switch {
	case x.users[uid] == nil:
		return nil, errors.New("Log in first.")
	case to == nil || to.Admin:
		return nil, errors.New("Pick who to ask.")
	case q.To == uid:
		return nil, errors.New("You can't ask yourself.")
	case q.Qty < 1 || q.Qty > MaxPosition:
		return nil, fmt.Errorf("Size must be 1–%d.", MaxPosition)
	case q.Tick < 1 || q.Tick > maxTick:
		return nil, fmt.Errorf("The tick size must be between 0.01 and %d.", maxTick/100)
	case q.Mins < 0 || q.Mins > 24*60:
		return nil, errors.New("Requests can stay open for at most a day.")
	case utf8.RuneCountInString(strings.TrimSpace(q.Text)) > maxRFQText:
		return nil, fmt.Errorf("Messages are limited to %d characters.", maxRFQText)
	}
	n := 0
	for _, r := range x.st.RFQs {
		if r.From == uid && r.live() {
			n++
		}
	}
	if n >= maxOpenRFQs {
		return nil, fmt.Errorf("You already have %d requests out; wait or cancel one.", maxOpenRFQs)
	}
	r := &RFQ{ID: x.id(), From: uid, To: q.To, Tick: q.Tick, Qty: q.Qty, Text: strings.TrimSpace(q.Text),
		Status: RFQOpen, Created: x.Now(), Expires: x.Now().Add(RFQLife)}
	if q.Mins > 0 {
		r.Expires = x.Now().Add(time.Duration(q.Mins) * time.Minute)
	}
	if q.MarketID != 0 {
		m := x.markets[q.MarketID]
		if m == nil || m.Status != Open {
			return nil, errors.New("That market isn't trading.")
		}
		if m.Kind == Binary && r.Tick > 100 {
			return nil, errors.New("Yes / No ticks are at most 100¢.")
		}
		r.MarketID, r.Kind, r.Mult = m.ID, m.Kind, m.Mult
	} else {
		r.Question = strings.TrimSpace(q.Question)
		if n := utf8.RuneCountInString(r.Question); n < 5 || n > 200 {
			return nil, errors.New("The question should be 5–200 characters.")
		}
		if q.Kind != Binary && q.Kind != Numeric {
			return nil, errors.New("Pick Yes / No or Number.")
		}
		if q.Kind == Binary && r.Tick > 100 {
			return nil, errors.New("Yes / No ticks are at most 100¢.")
		}
		r.Kind = q.Kind
	}
	if q.Offer {
		if err := x.checkQuote(r, q.Bid, q.Ask); err != nil {
			return nil, err
		}
		r.Offer, r.Bid, r.Ask, r.Status = true, ptr(q.Bid), ptr(q.Ask), RFQQuoted
	}
	x.st.RFQs = append(x.st.RFQs, r)
	if len(x.st.RFQs) > maxRFQs {
		x.st.RFQs = x.st.RFQs[len(x.st.RFQs)-maxRFQs:]
	}
	x.touchRFQ(r)
	what := r.Question
	if m := x.markets[r.MarketID]; m != nil {
		what = m.Question
	}
	body := fmt.Sprintf("%s · size %d", what, r.Qty)
	if r.Text != "" {
		body += "\n“" + r.Text + "”"
	}
	title := x.nameOf(uid) + " wants a price"
	if r.Offer {
		title = fmt.Sprintf("%s sent you a price: %s / %s", x.nameOf(uid), x.rfqPrice(r, q.Bid), x.rfqPrice(r, q.Ask))
	}
	x.note(r.To, title, body, fmt.Sprint("rfq", r.ID))
	return r, nil
}

func (x *Exchange) rfqWhat(r *RFQ) string {
	if m := x.markets[r.MarketID]; m != nil {
		return m.Question
	}
	return r.Question
}

// AnswerRFQ sets the quoter's two-sided price (replacing any earlier one), or
// with pass set lets the receiver pass on a request or a price sent to them.
func (x *Exchange) AnswerRFQ(uid, id, bid, ask int64, pass bool) error {
	r := x.rfq(id)
	if r == nil || (pass && r.To != uid) || (!pass && r.quoter() != uid) {
		return errors.New("Unknown request.")
	}
	if !r.live() {
		return errors.New("This request is closed.")
	}
	if pass {
		r.Status = RFQDeclined
		x.touchRFQ(r)
		x.note(r.From, x.nameOf(uid)+" passed", x.rfqWhat(r), fmt.Sprint("rfq", r.ID))
		return nil
	}
	if err := x.checkQuote(r, bid, ask); err != nil {
		return err
	}
	r.Bid, r.Ask, r.Status = ptr(bid), ptr(ask), RFQQuoted
	x.touchRFQ(r)
	x.note(r.taker(), fmt.Sprintf("%s quotes %s / %s", x.nameOf(uid), x.rfqPrice(r, bid), x.rfqPrice(r, ask)),
		fmt.Sprintf("%s · size %d", x.rfqWhat(r), r.Qty), fmt.Sprint("rfq", r.ID))
	return nil
}

func (x *Exchange) checkQuote(r *RFQ, bid, ask int64) error {
	switch {
	case bid >= ask:
		return errors.New("The bid must be below the ask.")
	case bid%r.Tick != 0 || ask%r.Tick != 0:
		return fmt.Errorf("Prices must be on the %s tick.", x.rfqPrice(r, r.Tick))
	case r.Kind == Binary && (bid < 0 || ask > 100):
		return errors.New("Prices must be between 0¢ and 100¢.")
	case abs(bid) > MaxPrice || abs(ask) > MaxPrice:
		return errors.New("That price is too large.")
	}
	if m := x.markets[r.MarketID]; m != nil {
		return m.inBounds(bid, ask)
	}
	return nil
}

// TradeRFQ fills the full size: the taker buys at the ask or sells at the bid.
func (x *Exchange) TradeRFQ(uid, id int64, side Side) error {
	r := x.rfq(id)
	if r == nil || r.taker() != uid {
		return errors.New("Unknown request.")
	}
	if r.Status != RFQQuoted {
		return errors.New("There's no live quote to trade on.")
	}
	price := *r.Ask
	buyer, seller := uid, r.quoter()
	if side == Sell {
		price, buyer, seller = *r.Bid, r.quoter(), uid
	} else if side != Buy {
		return errors.New("Buy or sell.")
	}
	m := x.markets[r.MarketID]
	if r.MarketID != 0 {
		if m == nil || m.Status != Open {
			return errors.New("That market isn't trading any more.")
		}
		for _, u := range []struct {
			id int64
			q  int64
		}{{buyer, r.Qty}, {seller, -r.Qty}} {
			if p := x.rpos[pkey{u.id, m.ID}]; p != nil && abs(p.Qty+u.q) > MaxPosition {
				return fmt.Errorf("That would take one of you past the ±%d RFQ position limit.", MaxPosition)
			}
		}
	} else {
		var err error
		if m, err = x.Propose(r.From, MarketSpec{Question: r.Question, Kind: r.Kind, Tick: r.Tick,
			Description: "Created from a request for quote by " + x.nameOf(r.From) + "."}); err != nil {
			return err
		}
	}
	t := &Trade{ID: x.id(), MarketID: m.ID, Price: price, Qty: r.Qty, BuyerID: buyer, SellerID: seller, Aggressor: side, Time: x.Now(), RFQ: true}
	x.st.Trades = append(x.st.Trades, t)
	x.applyTrade(t)
	r.Status, r.Side, r.Price, r.TradeMarket = RFQDone, side, price, m.ID
	x.touchMarket(m)
	x.touchRFQ(r)
	verb := "bought"
	if side == Sell {
		verb = "sold"
	}
	x.note(r.quoter(), fmt.Sprintf("%s %s %d @ %s", x.nameOf(uid), verb, r.Qty, x.rfqPrice(r, price)), x.rfqWhat(r), fmt.Sprint("rfq", r.ID))
	return nil
}

// CancelRFQ pulls the sender's live request or price.
func (x *Exchange) CancelRFQ(uid, id int64) error {
	r := x.rfq(id)
	if r == nil || r.From != uid {
		return errors.New("Unknown request.")
	}
	if !r.live() {
		return errors.New("This request is closed.")
	}
	r.Status = RFQCanceled
	x.touchRFQ(r)
	return nil
}

// expireRFQs closes live requests past their time. Returns true if any did.
func (x *Exchange) expireRFQs() bool {
	now, changed := x.Now(), false
	for _, r := range x.st.RFQs {
		if r.live() && !now.Before(r.Expires) {
			r.Status, changed = RFQExpired, true
			x.touchRFQ(r)
		}
	}
	return changed
}

// rfqPrice formats a price the way the request's market shows it.
func (x *Exchange) rfqPrice(r *RFQ, c int64) string {
	return FmtPrice(&Market{Kind: r.Kind, Mult: r.Mult}, c)
}

// RFQView is a request as one of its two traders sees it.
type RFQView struct {
	*RFQ
	FromName string `json:"fromName"`
	ToName   string `json:"toName"`
}

// RFQsFor lists uid's requests, sent and received, newest first (the last 30).
func (x *Exchange) RFQsFor(uid int64) []RFQView {
	out := []RFQView{}
	for i := len(x.st.RFQs) - 1; i >= 0 && len(out) < 30; i-- {
		if r := x.st.RFQs[i]; r.From == uid || r.To == uid {
			if x.masked(r.MarketID) || x.masked(r.TradeMarket) {
				c := *r
				c.Bid, c.Ask, c.Price = nil, nil, 0
				r = &c
			}
			out = append(out, RFQView{r, x.nameOf(r.From), x.nameOf(r.To)})
		}
	}
	return out
}
