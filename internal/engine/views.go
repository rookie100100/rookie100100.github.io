package engine

import (
	"math"
	"sort"
	"strconv"
	"time"
)

// ---- What the UI receives ----

type SeriesView struct {
	ID     int64      `json:"id"`
	Name   string     `json:"name"`
	Starts *time.Time `json:"starts,omitempty"`
}

type MarketSummary struct {
	ID          int64            `json:"id"`
	SeriesID    int64            `json:"seriesId"`
	Question    string           `json:"question"`
	Description string           `json:"description"`
	Kind        Kind             `json:"kind"`
	Min         int64            `json:"min"`
	Max         int64            `json:"max"`
	Tick        int64            `json:"tick"`
	Strike      int64            `json:"strike,omitempty"`
	Mult        int64            `json:"mult,omitempty"` // quoted price = price / Mult
	Of          int64            `json:"of,omitempty"`   // settles from this market's result
	Over        int64            `json:"over,omitempty"` // linked BINARY: YES if result > Over
	Word        string           `json:"word,omitempty"`
	Legs        []Leg            `json:"legs,omitempty"`    // a spread: first result minus second
	Counted     bool             `json:"counted,omitempty"` // has a live counter
	Count       int64            `json:"count"`
	CountLog    []CountHitView   `json:"countLog,omitempty"` // newest first
	Status      Status           `json:"status"`
	Proposer    string           `json:"proposer,omitempty"` // empty when proposed by the admin
	Created     time.Time        `json:"created"`
	AuctionEnds *time.Time       `json:"auctionEnds,omitempty"`
	Settle      *int64           `json:"settle,omitempty"`
	Resolutions []ResolutionView `json:"resolutions,omitempty"`
	Bid         *int64           `json:"bid,omitempty"`
	Ask         *int64           `json:"ask,omitempty"`
	Last        *int64           `json:"last,omitempty"`
	Volume      int64            `json:"volume"`
	Traders     int              `json:"traders"`
	// Indicative uncross during an auction.
	IndPrice *int64 `json:"indPrice,omitempty"`
	IndVol   int64  `json:"indVol,omitempty"`
	Masked   bool   `json:"masked,omitempty"` // finished, and its values are sent as "***"
}

type CountHitView struct {
	Name  string    `json:"name"`
	Delta int64     `json:"delta"`
	Time  time.Time `json:"time"`
}

type ResolutionView struct {
	ID       int64     `json:"id"`
	Proposer string    `json:"proposer"`
	Value    int64     `json:"value"`
	Status   string    `json:"status"`
	Affirm   []string  `json:"affirm"`
	Dispute  []string  `json:"dispute"`
	Created  time.Time `json:"created"`
	Masked   bool      `json:"masked,omitempty"`
}

type Level struct {
	Price int64 `json:"price"`
	Qty   int64 `json:"qty"`
}

type TradeView struct {
	Price     int64     `json:"price"`
	Qty       int64     `json:"qty"`
	Aggressor Side      `json:"aggressor,omitempty"`
	Time      time.Time `json:"time"`
	Buyer     string    `json:"buyer"`
	Seller    string    `json:"seller"`
	Masked    bool      `json:"masked,omitempty"`
}

type MarketDetail struct {
	ID   int64   `json:"id"`
	Bids []Level `json:"bids"`
	Asks []Level `json:"asks"`
	// A spread's implied book, from its legs' orders.
	ImpliedBids []Level     `json:"impliedBids,omitempty"`
	ImpliedAsks []Level     `json:"impliedAsks,omitempty"`
	Trades      []TradeView `json:"trades"` // newest first
	Chart       [][3]int64  `json:"chart"`  // trades: [unix ms, price, qty], oldest first
	Quotes      []Quote     `json:"quotes"` // best bid/ask history, oldest first
	// ChartEnd is where an archived market's charts stop (unix ms): when its result was proposed.
	ChartEnd int64    `json:"chartEnd,omitempty"`
	Holders  []Holder `json:"holders"` // everyone who has traded it, biggest net position first
}

type ChatView struct {
	ID       int64       `json:"id"`
	Name     string      `json:"name"`
	MarketID int64       `json:"marketId,omitempty"` // where it was sent from
	Text     string      `json:"text"`
	Time     time.Time   `json:"time"`
	Reacts   []ReactView `json:"reacts,omitempty"`
}

type ReactView struct {
	Emoji string   `json:"emoji"`
	Names []string `json:"names"`
}

// Holder is one user's net position in a market; the UI marks it to get PnL.
type Holder struct {
	Name  string `json:"name"`
	Qty   int64  `json:"qty"`
	Cash  int64  `json:"cash"`
	Limit int64  `json:"limit"`
	// Masked: Cash is sent as "***".
	Masked bool `json:"masked,omitempty"`
}

type PositionView struct {
	MarketID int64   `json:"marketId"`
	Qty      int64   `json:"qty"`
	Avg      float64 `json:"avg"`
	Cash     int64   `json:"cash"`
	PnL      float64 `json:"pnl"` // cents
	Masked   bool    `json:"masked,omitempty"`
}

type Me struct {
	ID        int64          `json:"id"`
	Name      string         `json:"name"`
	Admin     bool           `json:"admin"`
	RealName  string         `json:"realName"` // Name is what others see (the alias while anonymous)
	Anon      bool           `json:"anon"`
	Reporter  bool           `json:"reporter,omitempty"` // may post news
	Settler   bool           `json:"settler,omitempty"`  // may settle markets without a vote
	Orders    []*Order       `json:"orders"`
	Positions []PositionView `json:"positions"`
	PnL       float64        `json:"pnl"`
	MaskedPnL float64        `json:"maskedPnl,omitempty"` // the part of PnL from masked markets, all together
	FlipPnL   int64          `json:"flipPnl"`             // the part of PnL from coin flips
	Flips     []FlipView     `json:"flips"`               // your finished coin flips, newest first
	RFQs      []RFQView      `json:"rfqs"`                // sent and received, newest first
	// Private: your RFQ fills, so the UI can show P&L against each person.
	RFQTrades []TraderTrade `json:"rfqTrades"`
	Notices   []*Notice     `json:"notices"` // unread messages from the admin
}

type LBRow struct {
	ID     int64   `json:"id"` // 0 for anonymous users, so the row can't be tied to an account
	Anon   bool    `json:"anon,omitempty"`
	Rank   int     `json:"rank"`
	Name   string  `json:"name"`
	PnL    float64 `json:"pnl"`
	Equal  float64 `json:"equal"`      // equal-weighted P&L (see Leaderboard); the board ranks by it
	Real   float64 `json:"realized"`   // closed out or settled
	Unreal float64 `json:"unrealized"` // open qty vs mark, from average entry
	Trades int     `json:"trades"`
	Volume int64   `json:"volume"` // contracts traded, both sides counted per user
}

func ptr(v int64) *int64 { return &v }

func (x *Exchange) SeriesList() []SeriesView {
	out := make([]SeriesView, 0, len(x.st.Series))
	for _, s := range x.st.Series {
		out = append(out, SeriesView{s.ID, s.Name, s.Starts})
	}
	return out
}

// Summaries lists markets newest first. Rejected markets are left out unless admin.
func (x *Exchange) Summaries(admin bool) []MarketSummary {
	out := []MarketSummary{}
	for i := len(x.st.Markets) - 1; i >= 0; i-- {
		m := x.st.Markets[i]
		if m.Status == Rejected && !admin {
			continue
		}
		out = append(out, x.Summary(m))
	}
	return out
}

func (x *Exchange) Summary(m *Market) MarketSummary {
	s := MarketSummary{ID: m.ID, SeriesID: m.SeriesID, Question: m.Question, Description: m.Description,
		Kind: m.Kind, Min: m.Min, Max: m.Max, Tick: m.Tick, Strike: m.Strike, Mult: m.Mult, Of: m.Of, Over: m.Over, Word: m.Word, Legs: m.Legs, Status: m.Status, Created: m.Created,
		AuctionEnds: m.AuctionEnds, Settle: m.Settle, Volume: x.volume[m.ID], Masked: m.Masked}
	if u := x.users[m.ProposerID]; u != nil && !u.Admin {
		s.Proposer = u.Public()
	}
	if s.Counted = x.Counted(m); s.Counted {
		s.Count = m.Count
		for i := len(m.CountLog) - 1; i >= 0 && len(s.CountLog) < 5; i-- {
			h := m.CountLog[i]
			s.CountLog = append(s.CountLog, CountHitView{x.nameOf(h.UserID), h.Delta, h.Time})
		}
	}
	for _, r := range m.Resolutions {
		s.Resolutions = append(s.Resolutions, ResolutionView{r.ID, x.nameOf(r.ProposerID), r.Value, r.Status,
			x.names(r.Affirm), x.names(r.Dispute), r.Created, m.Masked})
	}
	if m.Status != Auction {
		s.Bid, s.Ask = x.top(m)
	} else if p, v, ok := Clearing(m); ok {
		s.IndPrice, s.IndVol = ptr(p), v
	}
	if p, ok := x.last[m.ID]; ok {
		s.Last = ptr(p)
	}
	seen := map[int64]bool{}
	for _, t := range x.mtrades[m.ID] {
		seen[t.BuyerID], seen[t.SellerID] = true, true
	}
	s.Traders = len(seen)
	return s
}

func (x *Exchange) names(ids []int64) []string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = x.nameOf(id)
	}
	return out
}

func levels(os []*Order) []Level {
	out := []Level{}
	for _, o := range os {
		if n := len(out); n > 0 && out[n-1].Price == o.Price {
			out[n-1].Qty += o.Remaining
		} else {
			if n == 25 {
				break
			}
			out = append(out, Level{o.Price, o.Remaining})
		}
	}
	return out
}

// ChatFeed is the last 150 global chat messages, oldest first.
func (x *Exchange) ChatFeed() []ChatView {
	cs := x.st.Lobby
	out := []ChatView{}
	for _, c := range cs[max(0, len(cs)-150):] {
		v := ChatView{ID: c.ID, Name: x.nameOf(c.UserID), MarketID: c.MarketID, Text: c.Text, Time: c.Time}
		for _, r := range c.Reacts {
			v.Reacts = append(v.Reacts, ReactView{r.Emoji, x.names(r.Users)})
		}
		out = append(out, v)
	}
	return out
}

// chartEnd is when an archived market's result was proposed: the vote that led
// to it, not one thrown out by disputes. A linked market follows the one it
// settles from; one settled without a proposal ends at its last activity.
func (x *Exchange) chartEnd(m *Market) int64 {
	if u := x.markets[m.Of]; u != nil && (u.Status == Settled || u.Status == Rejected) {
		m = u
	}
	var end int64
	for i := len(m.Resolutions) - 1; i >= 0 && m.Resolutions[i].Status != ResDisputed; i-- {
		end = m.Resolutions[i].Created.UnixMilli()
	}
	if end != 0 {
		return end
	}
	if qs := x.st.Quotes[m.ID]; len(qs) > 0 {
		end = qs[len(qs)-1].T
	}
	if ts := x.mtrades[m.ID]; len(ts) > 0 {
		end = max(end, ts[len(ts)-1].Time.UnixMilli())
	}
	return end
}

func (x *Exchange) Detail(m *Market) MarketDetail {
	d := MarketDetail{ID: m.ID, Bids: levels(m.Bids), Asks: levels(m.Asks), Trades: []TradeView{}, Chart: [][3]int64{}, Quotes: []Quote{}}
	d.ImpliedBids, d.ImpliedAsks = x.impliedLevels(m)
	ts := x.mtrades[m.ID]
	for i := len(ts) - 1; i >= 0 && len(d.Trades) < 50; i-- {
		t := ts[i]
		d.Trades = append(d.Trades, TradeView{t.Price, t.Qty, t.Aggressor, t.Time, x.nameOf(t.BuyerID), x.nameOf(t.SellerID), m.Masked})
	}
	for _, t := range ts[max(0, len(ts)-500):] {
		d.Chart = append(d.Chart, [3]int64{t.Time.UnixMilli(), t.Price, t.Qty})
	}
	qs := x.st.Quotes[m.ID]
	d.Quotes = append(d.Quotes, qs[max(0, len(qs)-1000):]...)
	if m.Status == Settled || m.Status == Rejected {
		d.ChartEnd = x.chartEnd(m)
	}
	if m.Masked {
		d.maskChart()
	}
	d.Holders = []Holder{}
	for k, p := range x.pos {
		if k.mid == m.ID {
			d.Holders = append(d.Holders, Holder{x.nameOf(k.uid), p.Qty, p.Cash, x.Limit(k.uid, k.mid), m.Masked})
		}
	}
	abs := func(v int64) int64 { return max(v, -v) }
	sort.Slice(d.Holders, func(i, j int) bool {
		a, b := d.Holders[i], d.Holders[j]
		if abs(a.Qty) != abs(b.Qty) {
			return abs(a.Qty) > abs(b.Qty)
		}
		return a.Name < b.Name
	})
	return d
}

// Mark is the value used for PnL: settlement, else mid, else last, else 50¢ / 0.
func (x *Exchange) Mark(m *Market) float64 {
	if m.Settle != nil {
		return float64(*m.Settle)
	}
	if bid, ask := x.top(m); m.Status != Auction && bid != nil && ask != nil {
		return float64(*bid+*ask) / 2
	}
	if p, ok := x.last[m.ID]; ok {
		return float64(p)
	}
	if m.Kind == Binary {
		return 50
	}
	return 0
}

func (x *Exchange) MeView(uid int64) *Me {
	u := x.users[uid]
	if u == nil {
		return nil
	}
	me := &Me{ID: u.ID, Name: u.Public(), RealName: u.Name, Anon: u.Alias != "", Admin: u.Admin, Reporter: u.Reporter, Settler: u.Settler, Orders: []*Order{}, Positions: []PositionView{}, RFQs: x.RFQsFor(uid), RFQTrades: []TraderTrade{}, Notices: []*Notice{}}
	for _, n := range u.Notices {
		if !n.Seen {
			me.Notices = append(me.Notices, x.shownNotice(n))
		}
	}
	for _, o := range x.sortedOrders() {
		if o.UserID == uid {
			me.Orders = append(me.Orders, o)
		}
	}
	for _, m := range x.st.Markets {
		p := x.pos[pkey{uid, m.ID}]
		if p == nil {
			continue
		}
		pnl := x.PnL(p, m)
		me.Positions = append(me.Positions, PositionView{m.ID, p.Qty, p.Avg, p.Cash, pnl, m.Masked})
		me.PnL += pnl
		if m.Masked {
			me.MaskedPnL += pnl
		}
	}
	me.FlipPnL, me.Flips = x.myFlips(uid)
	me.PnL += float64(me.FlipPnL)
	for _, t := range x.st.Trades {
		if t.RFQ && (t.BuyerID == uid || t.SellerID == uid) {
			me.RFQTrades = append(me.RFQTrades, x.traderTrade(t, uid))
		}
	}
	return me
}

// TraderTrade is one fill seen from one trader's side.
type TraderTrade struct {
	MarketID int64     `json:"marketId"`
	Side     Side      `json:"side"` // BUY or SELL, from this trader's side
	Price    int64     `json:"price"`
	Qty      int64     `json:"qty"`
	With     string    `json:"with"`  // counterparty
	Taker    bool      `json:"taker"` // this trader crossed the spread
	RFQ      bool      `json:"rfq,omitempty"`
	Time     time.Time `json:"time"`
	Masked   bool      `json:"masked,omitempty"`
}

type TraderView struct {
	ID        int64          `json:"id"`
	Name      string         `json:"name"`
	Positions []PositionView `json:"positions"`
	Trades    []TraderTrade  `json:"trades"` // newest first
}

// Trader is a public view of one (non-admin) trader: positions and every fill.
// Voided markets are left out unless admin is set. RFQ fills are private:
// only the trader themself (self) and the admin see them.
func (x *Exchange) Trader(uid int64, admin, self bool) *TraderView {
	u := x.users[uid]
	if u == nil || u.Admin || (u.Alias != "" && !admin) {
		return nil
	}
	v := &TraderView{ID: u.ID, Name: u.Public(), Positions: []PositionView{}, Trades: []TraderTrade{}}
	for _, m := range x.st.Markets {
		if p := x.pos[pkey{uid, m.ID}]; p != nil && (admin || m.Status != Rejected) {
			v.Positions = append(v.Positions, PositionView{m.ID, p.Qty, p.Avg, p.Cash, x.PnL(p, m), m.Masked})
		}
	}
	for i := len(x.st.Trades) - 1; i >= 0; i-- {
		t := x.st.Trades[i]
		if (t.BuyerID != uid && t.SellerID != uid) || (t.RFQ && !admin && !self) {
			continue
		}
		if m := x.markets[t.MarketID]; m == nil || (!admin && m.Status == Rejected) {
			continue
		}
		v.Trades = append(v.Trades, x.traderTrade(t, uid))
	}
	return v
}

// traderTrade is a fill seen from uid's side.
func (x *Exchange) traderTrade(t *Trade, uid int64) TraderTrade {
	tt := TraderTrade{MarketID: t.MarketID, Price: t.Price, Qty: t.Qty, Time: t.Time, Side: Buy, With: x.nameOf(t.SellerID), RFQ: t.RFQ, Masked: x.masked(t.MarketID)}
	if t.BuyerID != uid {
		tt.Side, tt.With = Sell, x.nameOf(t.BuyerID)
	}
	tt.Taker = t.Aggressor == tt.Side
	return tt
}

// EqualPot is what each market's winners share in the equal-weighted P&L, in cents.
const EqualPot = 100_00

// Leaderboard ranks everyone by equal-weighted P&L: each settled market's P&L is
// scaled so its winners make EqualPot between them (and its losers lose it), so
// price scale, multiplier and volume don't make one market count more than
// another. Open markets don't count: scaled up to a full pot, a thin new
// market's bid/ask moves would swing the whole ranking. Coin flips are in P&L
// but not in the equal-weighted one.
func (x *Exchange) Leaderboard() []LBRow {
	pot := map[int64]float64{} // market -> its winners' total P&L
	for k, p := range x.pos {
		if m := x.markets[k.mid]; m.Settle != nil {
			pot[k.mid] += max(x.PnL(p, m), 0)
		}
	}
	equal := map[int64]float64{}
	pnl, real := map[int64]float64{}, map[int64]float64{}
	trades := map[int64]int{}
	vol := map[int64]int64{}
	for k, p := range x.pos {
		m := x.markets[k.mid]
		v := x.PnL(p, m)
		pnl[k.uid] += v
		if pot[k.mid] >= 0.01 { // settled, and somebody won (more than float noise)
			equal[k.uid] += v / pot[k.mid] * EqualPot
		}
		if m.Settle != nil || m.Status == Rejected {
			real[k.uid] += v
		} else {
			real[k.uid] += float64(p.Cash) + float64(p.Qty)*p.Avg
		}
	}
	for _, f := range x.st.Flips {
		for _, uid := range []int64{f.From, f.To} {
			v := float64(f.pnl(uid))
			pnl[uid] += v
			real[uid] += v
		}
	}
	for _, t := range x.st.Trades {
		if t.RFQ {
			continue
		}
		trades[t.BuyerID]++
		trades[t.SellerID]++
		vol[t.BuyerID] += t.Qty
		vol[t.SellerID] += t.Qty
	}
	rows := []LBRow{}
	for uid, u := range x.users {
		if !u.Admin {
			v, id := pnl[uid], uid
			if u.Alias != "" {
				id = 0
			}
			rows = append(rows, LBRow{ID: id, Anon: u.Alias != "", Name: u.Public(), PnL: v, Equal: math.Round(equal[uid]), Real: real[uid], Unreal: v - real[uid], Trades: trades[uid], Volume: vol[uid]})
		}
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].Equal != rows[j].Equal {
			return rows[i].Equal > rows[j].Equal
		}
		return rows[i].Name < rows[j].Name
	})
	for i := range rows {
		rows[i].Rank = i + 1
		if i > 0 && rows[i].Equal == rows[i-1].Equal {
			rows[i].Rank = rows[i-1].Rank
		}
	}
	return rows
}

// TradesCSV returns every trade as CSV rows (admin export).
func (x *Exchange) TradesCSV() [][]string {
	rows := [][]string{{"time", "market_id", "question", "price", "qty", "buyer", "seller", "aggressor"}}
	for _, t := range x.st.Trades {
		m := x.markets[t.MarketID]
		ag := string(t.Aggressor)
		if ag == "" {
			ag = "AUCTION"
		}
		if t.RFQ {
			ag = "RFQ " + ag
		}
		rows = append(rows, []string{t.Time.Format(time.RFC3339), itoa(t.MarketID), m.Question, FmtPrice(m, t.Price),
			itoa(t.Qty), x.realName(t.BuyerID), x.realName(t.SellerID), ag})
	}
	return rows
}

// PositionsCSV returns every user's position and PnL per market (for settling up).
func (x *Exchange) PositionsCSV() [][]string {
	rows := [][]string{{"user", "via", "market_id", "question", "status", "qty", "cash_cents", "mark", "pnl_dollars"}}
	rows = append(rows, x.positionRows(x.pos, "book")...)
	rows = append(rows, x.positionRows(x.rpos, "rfq")...)
	for _, u := range x.st.Users { // coin flips: one line each, qty = how many
		n, v := int64(0), int64(0)
		for _, f := range x.st.Flips {
			if f.Status == FlipDone && (f.From == u.ID || f.To == u.ID) {
				n, v = n+1, v+f.pnl(u.ID)
			}
		}
		if n > 0 {
			rows = append(rows, []string{x.realName(u.ID), "flip", "", "Coin flips", "", itoa(n), itoa(v), "", ftoa(float64(v) / 100)})
		}
	}
	return rows
}

func (x *Exchange) positionRows(ps map[pkey]*Position, via string) [][]string {
	rows := [][]string{}
	keys := make([]pkey, 0, len(ps))
	for k := range ps {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].uid != keys[j].uid {
			return x.realName(keys[i].uid) < x.realName(keys[j].uid)
		}
		return keys[i].mid < keys[j].mid
	})
	for _, k := range keys {
		p, m := ps[k], x.markets[k.mid]
		mark := x.Mark(m)
		pnl := x.PnL(p, m) / 100
		rows = append(rows, []string{x.realName(k.uid), via, itoa(m.ID), m.Question, string(m.Status), itoa(p.Qty), itoa(p.Cash),
			ftoa(mark), ftoa(pnl)})
	}
	return rows
}

func itoa(v int64) string   { return strconv.FormatInt(v, 10) }
func ftoa(v float64) string { return strconv.FormatFloat(v, 'f', 2, 64) }

// ---------------------------------------------------------------- bots

// Book is the light market view the bot stream sends: no chart, history or holders.
type Book struct {
	MarketID int64   `json:"marketId"`
	Seq      int64   `json:"seq"` // goes up with every change anywhere on the exchange
	Status   Status  `json:"status"`
	Bids     []Level `json:"bids"`
	Asks     []Level `json:"asks"`
	// A spread's implied book, from its legs' orders.
	ImpliedBids []Level `json:"impliedBids,omitempty"`
	ImpliedAsks []Level `json:"impliedAsks,omitempty"`
	Last        *int64  `json:"last,omitempty"`
	Masked      bool    `json:"masked,omitempty"`
}

func (x *Exchange) Book(m *Market) Book {
	b := Book{MarketID: m.ID, Seq: x.st.NextID, Status: m.Status, Bids: levels(m.Bids), Asks: levels(m.Asks), Masked: m.Masked}
	b.ImpliedBids, b.ImpliedAsks = x.impliedLevels(m)
	if p, ok := x.last[m.ID]; ok {
		b.Last = ptr(p)
	}
	return b
}

// PublicTrade is a trade on the bot stream.
type PublicTrade struct {
	Seq       int64     `json:"seq"` // the trade id
	MarketID  int64     `json:"marketId"`
	Price     int64     `json:"price"`
	Qty       int64     `json:"qty"`
	Aggressor Side      `json:"aggressor,omitempty"`
	Time      time.Time `json:"time"`
}

func PublicTradeOf(t *Trade) PublicTrade {
	return PublicTrade{t.ID, t.MarketID, t.Price, t.Qty, t.Aggressor, t.Time}
}

// BotMe is the bot stream's account view: open orders and positions only.
type BotMe struct {
	ID        int64          `json:"id"`
	Orders    []*Order       `json:"orders"`
	Positions []PositionView `json:"positions"`
}

func (x *Exchange) BotMe(uid int64) *BotMe {
	if x.users[uid] == nil {
		return nil
	}
	me := &BotMe{ID: uid, Orders: []*Order{}, Positions: []PositionView{}}
	for _, o := range x.sortedOrders() {
		if o.UserID == uid {
			me.Orders = append(me.Orders, o)
		}
	}
	for _, m := range x.st.Markets {
		if p := x.pos[pkey{uid, m.ID}]; p != nil {
			me.Positions = append(me.Positions, PositionView{m.ID, p.Qty, p.Avg, p.Cash, x.PnL(p, m), m.Masked})
		}
	}
	return me
}

// FillsSince is uid's order-book fills with seq > since, oldest first, at most
// 1000. Rebuilt from trades, so clientId and remaining aren't included.
// Trade ids only go up, so the trades are in seq order.
func (x *Exchange) FillsSince(uid, since int64) []Fill {
	ts := x.st.Trades
	i := sort.Search(len(ts), func(i int) bool { return ts[i].ID > since })
	out := []Fill{}
	for _, t := range ts[i:] {
		if t.RFQ || len(out) >= 1000 {
			continue
		}
		for _, s := range []struct {
			uid, oid int64
			side     Side
		}{{t.BuyerID, t.BuyOrder, Buy}, {t.SellerID, t.SellOrder, Sell}} {
			if s.uid == uid {
				out = append(out, Fill{Seq: t.ID, OrderID: s.oid, MarketID: t.MarketID, Side: s.side, Price: t.Price, Qty: t.Qty,
					Taker: t.Aggressor == s.side, Time: t.Time, Masked: x.masked(t.MarketID)})
			}
		}
	}
	return out
}
