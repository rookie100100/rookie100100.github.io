// Package engine is the exchange: users, series, markets, limit order books,
// opening auctions and settlement. It is not safe for concurrent use; the
// server serialises every call behind one mutex.
//
// All prices are int64 cents. Binary markets trade 0..100 (a YES share pays
// $1); other markets have no price bounds (beyond ±MaxPrice) and pay the
// settled value. There is no collateral: everyone settles up afterwards.
package engine

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

type Side string

const (
	Buy  Side = "BUY"
	Sell Side = "SELL"
)

type Status string

const (
	Proposed Status = "PROPOSED" // user proposal waiting for the admin
	Pending  Status = "PENDING"  // approved, not trading yet
	Auction  Status = "AUCTION"  // collecting orders, no matching
	Open     Status = "OPEN"     // continuous trading
	Closed   Status = "CLOSED"   // halted, book cleared
	Settled  Status = "SETTLED"
	Rejected Status = "REJECTED"
)

type Kind string

const (
	Binary  Kind = "BINARY"
	Numeric Kind = "NUMERIC"
	Call    Kind = "CALL" // pays max(result − strike, 0)
	Put     Kind = "PUT"  // pays max(strike − result, 0)
	// Straddle pays |result − strike|. Admin only.
	Straddle Kind = "STRADDLE"
)

const (
	MaxQty           = 10_000
	MaxPosition      = 15  // per user per market, long or short
	MaxChat          = 500 // chat messages kept
	MaxChatLen       = 300 // characters per message
	MaxRestingOrders = 200
	MaxOrdersPerMin  = 60           // orders placed per user per rolling minute (cancels are free)
	MaxPrice         = 1_000_000_00 // sanity cap on non-binary prices ($1m)
	maxQuotes        = 2000         // best bid/ask history kept per market
)

type User struct {
	ID       int64      `json:"id"`
	Name     string     `json:"name"`
	Admin    bool       `json:"admin,omitempty"`
	Tokens   []string   `json:"tokens"` // SHA-256 hashes of login cookies
	PinSalt  string     `json:"pinSalt,omitempty"`
	PinHash  string     `json:"pinHash,omitempty"`  // SHA-256(salt + PIN)
	Alias    string     `json:"alias,omitempty"`    // set while anonymous: shown instead of Name
	Push     []*PushSub `json:"push,omitempty"`     // Web Push subscriptions, one per device
	Notices  []*Notice  `json:"notices,omitempty"`  // messages from the admin, newest last
	Reporter bool       `json:"reporter,omitempty"` // may post news (as the admin can)
	Settler  bool       `json:"settler,omitempty"`  // may settle a live market alone, without a vote, and change its multiplier
	Created  time.Time  `json:"created"`
}

type Series struct {
	ID      int64      `json:"id"`
	Name    string     `json:"name"`
	Starts  *time.Time `json:"starts,omitempty"` // when the lecture starts ("good till opening")
	Created time.Time  `json:"created"`
}

type Order struct {
	ID          int64      `json:"id"`
	UserID      int64      `json:"userId"`
	MarketID    int64      `json:"marketId"`
	Side        Side       `json:"side"`
	Price       int64      `json:"price"`
	Qty         int64      `json:"qty"`
	Remaining   int64      `json:"remaining"`
	AuctionOnly bool       `json:"auctionOnly,omitempty"`
	Expires     *time.Time `json:"expires,omitempty"`
	Created     time.Time  `json:"created"`
	ClientID    string     `json:"clientId,omitempty"` // the placer's own tag, echoed on fills
}

type Market struct {
	ID          int64  `json:"id"`
	SeriesID    int64  `json:"seriesId"`
	Question    string `json:"question"`
	Description string `json:"description"`
	Kind        Kind   `json:"kind"`
	Min         int64  `json:"min"`
	Max         int64  `json:"max"`
	Tick        int64  `json:"tick"`
	Strike      int64  `json:"strike,omitempty"` // CALL/PUT, in cents
	// Mult (0 = 1) makes each 1.00 of the quoted price worth $Mult. Prices are
	// stored in P&L cents, so only showing and typing them divides by it: with
	// Mult 100, a stored 492_00 is quoted as 4.92.
	Mult int64 `json:"mult,omitempty"`
	// Of links this market to a NUMERIC market in its series: settling that one
	// settles this one from the same result (a BINARY is YES if result > Over).
	Of   int64  `json:"of,omitempty"`
	Over int64  `json:"over,omitempty"`
	Word string `json:"word,omitempty"` // a "will the lecturer say it" strike (BINARY)
	// Legs make this a spread: it pays the first market's result minus the
	// second's, so it can go negative. Shown with each leg's fair; it still
	// settles on its own. No UI to set them (edit state.json).
	Legs []Leg `json:"legs,omitempty"`
	// Live tally anyone can bump during the lecture (count markets only).
	Count       int64         `json:"count,omitempty"`
	CountLog    []*CountHit   `json:"countLog,omitempty"` // newest last, the last MaxCountLog kept
	Status      Status        `json:"status"`
	ProposerID  int64         `json:"proposerId"`
	Created     time.Time     `json:"created"`
	AuctionEnds *time.Time    `json:"auctionEnds,omitempty"`
	Settle      *int64        `json:"settle,omitempty"`
	Resolutions []*Resolution `json:"resolutions,omitempty"` // proposed results, oldest first
	Bids        []*Order      `json:"bids"`                  // best first, then oldest first
	Asks        []*Order      `json:"asks"`
	// Masked hides every price, result and P&L of a finished market from the
	// site and the API (see mask.go). The values here stay real.
	Masked bool `json:"masked,omitempty"`
}

// Leg is one side of a spread market.
type Leg struct {
	MarketID int64  `json:"marketId"`
	Name     string `json:"name"`
}

// CountHit is one bump of a live counter.
type CountHit struct {
	UserID int64     `json:"userId"`
	Delta  int64     `json:"delta"`
	Time   time.Time `json:"time"`
}

const MaxCountLog = 30

// Resolution is a user's proposed result for a market. It settles the market
// once VotesNeeded people (the proposer included) affirm it, and is thrown out
// once VotesNeeded people dispute it. Votes are public.
type Resolution struct {
	ID         int64     `json:"id"`
	ProposerID int64     `json:"proposerId"`
	Value      int64     `json:"value"` // as the admin would settle: 0/100, a value, or an option's result
	Status     string    `json:"status"`
	Affirm     []int64   `json:"affirm"`
	Dispute    []int64   `json:"dispute"`
	Created    time.Time `json:"created"`
}

const (
	VotesNeeded = 5
	ResVoting   = "VOTING"
	ResAffirmed = "AFFIRMED"
	ResDisputed = "DISPUTED"
	ResVoid     = "VOID" // the admin settled the market another way
)

type Trade struct {
	ID        int64     `json:"id"`
	MarketID  int64     `json:"marketId"`
	Price     int64     `json:"price"`
	Qty       int64     `json:"qty"`
	BuyerID   int64     `json:"buyerId"`
	SellerID  int64     `json:"sellerId"`
	Aggressor Side      `json:"aggressor,omitempty"` // empty for auction fills
	Time      time.Time `json:"time"`
	BuyOrder  int64     `json:"buyOrder,omitempty"` // order ids (0 on RFQ trades and old trades)
	SellOrder int64     `json:"sellOrder,omitempty"`
	// RFQ trades are kept apart: their own positions and P&L, and they don't
	// move the market's last price, volume or chart.
	RFQ bool `json:"rfq,omitempty"`
}

// State is everything that is saved to disk.
type State struct {
	NextID  int64     `json:"nextId"`
	Users   []*User   `json:"users"`
	Series  []*Series `json:"series"`
	Markets []*Market `json:"markets"`
	Trades  []*Trade  `json:"trades"`
	// Best bid/ask after every change, per market (for charts).
	Quotes map[int64][]Quote `json:"quotes,omitempty"`
	// Position-limit raises from before raising was removed (record only).
	Raises []*LimitRaise `json:"raises,omitempty"`
	// Chat from when each market had its own; merged into Lobby on load.
	Chat map[int64][]*ChatMsg `json:"chat,omitempty"`
	// The one global chat, oldest first, the last MaxChat kept.
	Lobby []*ChatMsg `json:"lobby,omitempty"`
	// Admin news, oldest first, the last maxNews kept.
	News []*News `json:"news,omitempty"`
	// Requests for quote, oldest first, the last maxRFQs kept.
	RFQs []*RFQ `json:"rfqs,omitempty"`
	// Coin flips, oldest request first. Finished ones all stay: they are P&L.
	Flips []*Flip `json:"flips,omitempty"`
}

type ChatMsg struct {
	ID     int64 `json:"id,omitempty"`
	UserID int64 `json:"userId"`
	// MarketID is the market page it was sent from (0: none).
	MarketID int64     `json:"marketId,omitempty"`
	Text     string    `json:"text"`
	Time     time.Time `json:"time"`
	Reacts   []*React  `json:"reacts,omitempty"` // in order of first use
}

// React is one emoji on a chat message and who added it.
type React struct {
	Emoji string  `json:"emoji"`
	Users []int64 `json:"users"`
}

// Emojis are the reactions allowed on chat messages.
var Emojis = []string{"👍", "👎", "😂", "🔥", "🚀", "💀", "👀", "❤️"}

// LimitRaise records a user lifting their own position limit in a market.
// Raising was removed (Dec 10); old records stay in the state but are ignored.
type LimitRaise struct {
	UserID   int64     `json:"userId"`
	MarketID int64     `json:"marketId"`
	Max      int64     `json:"max"` // the new limit
	Time     time.Time `json:"time"`
}

// Quote is the top of the book at a moment; nil means that side was empty.
type Quote struct {
	T   int64  `json:"t"` // unix ms
	Bid *int64 `json:"b,omitempty"`
	Ask *int64 `json:"a,omitempty"`
}

type Position struct {
	Qty  int64   `json:"qty"`
	Cash int64   `json:"cash"` // cents received minus cents paid
	Avg  float64 `json:"avg"`  // average entry of the open position
}

type pkey struct{ uid, mid int64 }

// Dirty says what changed since the last Drain.
type Dirty struct {
	List    bool           // market summaries / series
	Markets map[int64]bool // books / trades
	Users   map[int64]bool // private views
	Chat    bool
	News    bool
	Flips   bool
	Save    bool
	Notes   []Note   // push notifications to send
	Fills   []Fill   // order-book fills, one per side, in trade order
	Trades  []*Trade // new order-book trades
}

// Fill is one side of an order-book trade, sent only to the trader whose order
// it was. Seq is the trade id: it only goes up, so a bot can catch up after a
// reconnect with GET /api/fills?since=<last seq>.
type Fill struct {
	Seq       int64     `json:"seq"`
	OrderID   int64     `json:"orderId"`
	ClientID  string    `json:"clientId,omitempty"`
	MarketID  int64     `json:"marketId"`
	Side      Side      `json:"side"`
	Price     int64     `json:"price"`
	Qty       int64     `json:"qty"`
	Remaining *int64    `json:"remaining,omitempty"` // left on the order after this fill (not on catch-up)
	Taker     bool      `json:"taker"`
	Time      time.Time `json:"time"`
	Masked    bool      `json:"masked,omitempty"`
	userID    int64
}

// UserID is the trader the fill belongs to.
func (f Fill) UserID() int64 { return f.userID }

// Note is a push notification for one user.
type Note struct {
	UserID int64
	Title  string
	Body   string
	Tag    string
	URL    string
}

// Notice is a message from the admin to one trader, shown until acknowledged.
type Notice struct {
	ID   int64     `json:"id"`
	Text string    `json:"text"`
	Time time.Time `json:"time"`
	Seen bool      `json:"seen,omitempty"`
	// MarketID is set on new-market announcements: the pop-up links to it.
	MarketID int64 `json:"marketId,omitempty"`
	News     bool  `json:"news,omitempty"` // a news item (same id), maybe about MarketID
}

// News is an announcement to everyone from the admin or a reporter (a trader
// allowed to post news), listed on the home page.
type News struct {
	ID       int64     `json:"id"`
	UserID   int64     `json:"userId,omitempty"` // the reporter; 0 for the admin
	Text     string    `json:"text"`
	MarketID int64     `json:"marketId,omitempty"` // the market it's about, if any
	Time     time.Time `json:"time"`
	Masked   bool      `json:"masked,omitempty"` // amounts in Text show as $***
}

const maxNews = 50

// PostNews publishes a news item: a pop-up for every trader, a push for anyone
// with notifications on, and an entry on the home page.
func (x *Exchange) PostNews(uid int64, text string, mid int64) error {
	by := x.users[uid]
	if by == nil || !by.Admin && !by.Reporter {
		return errors.New("You can't post news.")
	}
	text = strings.TrimSpace(text)
	if text == "" || utf8.RuneCountInString(text) > 300 {
		return errors.New("News is 1–300 characters.")
	}
	url := "#/"
	if mid != 0 {
		if m := x.markets[mid]; m == nil || m.Status == Rejected {
			return errors.New("Unknown market.")
		}
		url = fmt.Sprint("#/m/", mid)
	}
	n, title := &News{ID: x.id(), Text: text, MarketID: mid, Time: x.Now()}, "PEX news"
	if !by.Admin {
		n.UserID, title = uid, "PEX news from "+by.Public()
	}
	x.st.News = append(x.st.News, n)
	x.st.News = x.st.News[max(0, len(x.st.News)-maxNews):]
	x.dirty.News, x.dirty.Save = true, true
	for _, u := range x.st.Users {
		if u.Admin || u.ID == uid {
			continue
		}
		u.Notices = append(u.Notices, &Notice{ID: n.ID, Text: text, Time: n.Time, MarketID: mid, News: true})
		u.Notices = u.Notices[max(0, len(u.Notices)-20):]
		x.touchUser(u.ID)
		x.dirty.Notes = append(x.dirty.Notes, Note{u.ID, title, text, fmt.Sprint("news", n.ID), url})
	}
	return nil
}

// DeleteNews takes a news item down, along with any pop-ups not yet dismissed.
// Reporters can only take down their own.
func (x *Exchange) DeleteNews(uid, id int64) error {
	i := slices.IndexFunc(x.st.News, func(n *News) bool { return n.ID == id })
	if i < 0 {
		return errors.New("That news item is already gone.")
	}
	if u := x.users[uid]; u == nil || !u.Admin && x.st.News[i].UserID != uid {
		return errors.New("You can only delete your own news.")
	}
	x.st.News = slices.Delete(x.st.News, i, i+1)
	x.dirty.News, x.dirty.Save = true, true
	for _, u := range x.st.Users {
		k := len(u.Notices)
		u.Notices = slices.DeleteFunc(u.Notices, func(n *Notice) bool { return n.News && n.ID == id })
		if len(u.Notices) != k {
			x.touchUser(u.ID)
		}
	}
	return nil
}

// NewsFeed lists the news, newest first.
func (x *Exchange) NewsFeed() []NewsView {
	out := []NewsView{}
	for _, n := range slices.Backward(x.st.News) {
		v := NewsView{ID: n.ID, Text: n.shown(), MarketID: n.MarketID, Time: n.Time}
		if n.UserID != 0 {
			v.By = x.nameOf(n.UserID)
		}
		out = append(out, v)
	}
	return out
}

// NewsView is a news item as everyone sees it (By is empty for the admin's).
type NewsView struct {
	ID       int64     `json:"id"`
	By       string    `json:"by,omitempty"`
	Text     string    `json:"text"`
	MarketID int64     `json:"marketId,omitempty"`
	Time     time.Time `json:"time"`
}

// announce tells every trader except uid that market m has launched: a pop-up on
// the site (until dismissed) and a push for anyone with notifications on.
func (x *Exchange) announce(m *Market, uid int64) {
	text := m.Question
	if s := x.series[m.SeriesID]; s != nil {
		text = s.Name + " · " + text
	}
	id := x.id()
	for _, u := range x.st.Users {
		if u.Admin || u.ID == uid {
			continue
		}
		u.Notices = append(u.Notices, &Notice{ID: id, Text: text, Time: x.Now(), MarketID: m.ID})
		if len(u.Notices) > 20 {
			u.Notices = u.Notices[len(u.Notices)-20:]
		}
		x.touchUser(u.ID)
		x.dirty.Notes = append(x.dirty.Notes, Note{u.ID, "New market launched", text, fmt.Sprint("market", m.ID), fmt.Sprint("#/m/", m.ID)})
	}
}

// SendNotice messages one trader (by login name) from the admin.
func (x *Exchange) SendNotice(name, text string) error {
	u := x.byName[nameKey(name)]
	text = strings.TrimSpace(text)
	switch {
	case u == nil || u.Admin:
		return errors.New("No trader by that name.")
	case text == "" || utf8.RuneCountInString(text) > 1000:
		return errors.New("Messages are 1–1000 characters.")
	}
	n := &Notice{ID: x.id(), Text: text, Time: x.Now()}
	u.Notices = append(u.Notices, n)
	if len(u.Notices) > 20 {
		u.Notices = u.Notices[len(u.Notices)-20:]
	}
	x.touchUser(u.ID) // shown as an on-site pop-up they acknowledge; no push
	return nil
}

// AckNotice marks one of uid's notices as read.
func (x *Exchange) AckNotice(uid, id int64) {
	if u := x.users[uid]; u != nil {
		for _, n := range u.Notices {
			if n.ID == id {
				n.Seen = true
				x.touchUser(uid)
			}
		}
	}
}

// PushSub is a browser's Web Push subscription.
type PushSub struct {
	Endpoint string `json:"endpoint"`
	P256dh   string `json:"p256dh"`
	Auth     string `json:"auth"`
}

// SetPush saves a device's push subscription for uid (moving it from any
// other user who had it: the device changed hands).
func (x *Exchange) SetPush(uid int64, s PushSub) error {
	u := x.users[uid]
	if u == nil || !strings.HasPrefix(s.Endpoint, "https://") || len(s.Endpoint) > 1000 || s.P256dh == "" || s.Auth == "" {
		return errors.New("Bad subscription.")
	}
	x.DropPush(s.Endpoint)
	u.Push = append(u.Push, &s)
	if len(u.Push) > 5 {
		u.Push = u.Push[len(u.Push)-5:]
	}
	x.dirty.Save = true
	return nil
}

// DropPush forgets a subscription the push service says is gone.
func (x *Exchange) DropPush(endpoint string) {
	for _, u := range x.st.Users {
		u.Push = slices.DeleteFunc(u.Push, func(p *PushSub) bool { return p.Endpoint == endpoint })
	}
	x.dirty.Save = true
}

// PushSubs returns a copy of uid's subscriptions.
func (x *Exchange) PushSubs(uid int64) []PushSub {
	out := []PushSub{}
	if u := x.users[uid]; u != nil {
		for _, p := range u.Push {
			out = append(out, *p)
		}
	}
	return out
}

func (x *Exchange) note(uid int64, title, body, tag string) {
	x.dirty.Notes = append(x.dirty.Notes, Note{uid, title, body, tag, "#/rfq"})
}

type Exchange struct {
	Now func() time.Time
	st  *State

	users   map[int64]*User
	byName  map[string]*User
	byToken map[string]*User
	markets map[int64]*Market
	series  map[int64]*Series
	orders  map[int64]*Order
	pos     map[pkey]*Position
	rpos    map[pkey]*Position // positions from RFQ trades
	mtrades map[int64][]*Trade
	last    map[int64]int64
	volume  map[int64]int64
	dirty   Dirty
	fails   map[int64]*pinFails   // wrong-PIN counts, in memory only
	placed  map[int64][]time.Time // recent order times per user, for MaxOrdersPerMin
}

type pinFails struct {
	n     int
	until time.Time
}

// New builds an exchange from saved state (nil for a fresh one).
func New(st *State, now func() time.Time) *Exchange {
	if st == nil {
		st = &State{}
	}
	if now == nil {
		now = time.Now
	}
	if st.NextID == 0 {
		st.NextID = 1
	}
	if st.Quotes == nil {
		st.Quotes = map[int64][]Quote{}
	}
	x := &Exchange{Now: func() time.Time { return now().UTC() }, st: st,
		users: map[int64]*User{}, byName: map[string]*User{}, byToken: map[string]*User{},
		markets: map[int64]*Market{}, series: map[int64]*Series{}, orders: map[int64]*Order{},
		pos: map[pkey]*Position{}, rpos: map[pkey]*Position{}, mtrades: map[int64][]*Trade{}, last: map[int64]int64{}, volume: map[int64]int64{}, fails: map[int64]*pinFails{}, placed: map[int64][]time.Time{}}
	x.resetDirty()
	for _, u := range st.Users {
		x.indexUser(u)
	}
	for _, s := range st.Series {
		x.series[s.ID] = s
	}
	for _, m := range st.Markets {
		if m.Status == Pending { // markets now open as soon as they exist
			m.Status = Open
		}
		x.markets[m.ID] = m
		for _, o := range append(append([]*Order{}, m.Bids...), m.Asks...) {
			x.orders[o.ID] = o
		}
	}
	for _, t := range st.Trades {
		x.applyTrade(t)
	}
	for _, m := range st.Markets {
		if len(st.Quotes[m.ID]) == 0 {
			x.recordQuote(m) // books saved before quotes were kept
		}
	}
	if len(st.Chat) > 0 { // per-market chats from before chat went global
		for mid, cs := range st.Chat {
			for _, c := range cs {
				c.MarketID = mid
				st.Lobby = append(st.Lobby, c)
			}
		}
		sort.SliceStable(st.Lobby, func(i, j int) bool { return st.Lobby[i].Time.Before(st.Lobby[j].Time) })
		st.Lobby = st.Lobby[max(0, len(st.Lobby)-MaxChat):]
		st.Chat = nil
		x.dirty.Save = true
	}
	for _, c := range st.Lobby {
		if c.ID == 0 { // messages saved before reactions existed
			c.ID = x.id()
			x.dirty.Save = true
		}
	}
	return x
}

// State returns the live state for saving (marshal it under the lock).
func (x *Exchange) State() *State { return x.st }

func (x *Exchange) id() int64 {
	x.st.NextID++
	return x.st.NextID - 1
}

func (x *Exchange) resetDirty() {
	x.dirty = Dirty{Markets: map[int64]bool{}, Users: map[int64]bool{}}
}

// Drain returns and clears the change set.
func (x *Exchange) Drain() Dirty {
	d := x.dirty
	x.resetDirty()
	return d
}

func (x *Exchange) touchMarket(m *Market) {
	x.recordQuote(m)
	x.dirty.List = true
	x.dirty.Markets[m.ID] = true
	for _, s := range x.spreadsOf(m) { // its implied prices may have moved
		x.dirty.Markets[s.ID] = true
		x.recordQuote(s)
	}
	x.dirty.Save = true
}

// recordQuote appends the market's best bid/ask if it changed. Auction books
// may cross, so an auction records an empty quote.
func (x *Exchange) recordQuote(m *Market) {
	q := Quote{T: x.Now().UnixMilli()}
	if m.Status == Open {
		q.Bid, q.Ask = x.top(m)
	}
	qs := x.st.Quotes[m.ID]
	if n := len(qs); n > 0 && eqp(qs[n-1].Bid, q.Bid) && eqp(qs[n-1].Ask, q.Ask) {
		return
	} else if n == 0 && q.Bid == nil && q.Ask == nil {
		return
	}
	if len(qs) >= maxQuotes {
		qs = append(qs[:0], qs[len(qs)-maxQuotes+1:]...)
	}
	x.st.Quotes[m.ID] = append(qs, q)
}

func eqp(a, b *int64) bool { return (a == nil && b == nil) || (a != nil && b != nil && *a == *b) }

func (x *Exchange) touchUser(uid int64) {
	x.dirty.Users[uid] = true
	x.dirty.Save = true
}

// ---------------------------------------------------------------- users

func nameKey(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

// ValidName checks a login name. Everyone but admin logs in as first_last
// (letters, with - or ' inside a part), stored in lower case.
func ValidName(raw string) (string, error) {
	name := strings.ToLower(strings.TrimSpace(raw))
	if name == "admin" {
		return name, nil
	}
	if len(name) > 30 {
		return "", errors.New("Names are at most 30 characters.")
	}
	parts := strings.Split(name, "_")
	ok := len(parts) == 2
	for _, p := range parts {
		if !ok || p == "" || !isLetter(rune(p[0])) || !isLetter(rune(p[len(p)-1])) {
			ok = false
			break
		}
		for _, r := range p {
			if !isLetter(r) && r != '-' && r != '\'' {
				ok = false
			}
		}
	}
	if !ok {
		return "", errors.New("Log in as firstname_lastname, e.g. jane_smith.")
	}
	return name, nil
}

func isLetter(r rune) bool { return r >= 'a' && r <= 'z' }

// ValidPin checks a PIN: 4 to 8 digits.
func ValidPin(pin string) error {
	if len(pin) < 4 || len(pin) > 8 || strings.Trim(pin, "0123456789") != "" {
		return errors.New("Your PIN must be 4–8 digits.")
	}
	return nil
}

func pinHash(salt, pin string) string {
	h := sha256.Sum256([]byte(salt + pin))
	return hex.EncodeToString(h[:])
}

// IsAdminName reports whether a login name is the reserved admin name.
func IsAdminName(name string) bool { return nameKey(name) == "admin" }

func (x *Exchange) indexUser(u *User) {
	x.users[u.ID] = u
	x.byName[nameKey(u.Name)] = u
	for _, t := range u.Tokens {
		x.byToken[t] = u
	}
}

// Login finds or creates the user with this name and attaches a token hash.
// The caller has already checked the admin password for the admin name.
// Login logs a user in, creating the account on first use. Everyone but
// admin (checked by the server) needs a PIN; an existing account without one
// takes the PIN given. created says whether this is the first login.
func (x *Exchange) Login(raw, pin, tokenHash string) (u *User, created bool, err error) {
	name, err := ValidName(raw)
	if err != nil {
		return nil, false, err
	}
	u = x.byName[nameKey(name)]
	if !IsAdminName(name) {
		if err := ValidPin(pin); err != nil {
			return nil, false, err
		}
		if u != nil && u.PinHash != "" {
			f := x.fails[u.ID]
			if f != nil && x.Now().Before(f.until) {
				return nil, false, errors.New("Too many wrong PINs. Try again in a few minutes.")
			}
			if subtle.ConstantTimeCompare([]byte(pinHash(u.PinSalt, pin)), []byte(u.PinHash)) != 1 {
				if f == nil {
					f = &pinFails{}
					x.fails[u.ID] = f
				}
				if f.n++; f.n >= 5 {
					f.n, f.until = 0, x.Now().Add(5*time.Minute)
				}
				return nil, false, errors.New("Wrong PIN for " + u.Name + ".")
			}
			delete(x.fails, u.ID)
		}
	}
	if u == nil {
		u = &User{ID: x.id(), Name: name, Admin: IsAdminName(name), Created: x.Now()}
		x.st.Users = append(x.st.Users, u)
		created = true
	}
	if !u.Admin && u.PinHash == "" {
		b := make([]byte, 16)
		rand.Read(b)
		u.PinSalt = hex.EncodeToString(b)
		u.PinHash = pinHash(u.PinSalt, pin)
	}
	u.Tokens = append(u.Tokens, tokenHash)
	if len(u.Tokens) > 20 {
		delete(x.byToken, u.Tokens[0])
		u.Tokens = u.Tokens[1:]
	}
	x.indexUser(u)
	if created {
		x.dirty.Users[u.ID] = true // puts the new user on the leaderboard
	}
	x.dirty.Save = true
	return u, created, nil
}

// Logout forgets one token.
func (x *Exchange) Logout(tokenHash string) {
	u := x.byToken[tokenHash]
	if u == nil {
		return
	}
	delete(x.byToken, tokenHash)
	for i, t := range u.Tokens {
		if t == tokenHash {
			u.Tokens = append(u.Tokens[:i], u.Tokens[i+1:]...)
			break
		}
	}
	x.dirty.Save = true
}

func (x *Exchange) UserByToken(h string) *User { return x.byToken[h] }
func (x *Exchange) User(id int64) *User        { return x.users[id] }
func (x *Exchange) Market(id int64) *Market    { return x.markets[id] }

// nameOf is the name others see: the alias while the user is anonymous.
func (x *Exchange) nameOf(uid int64) string {
	if u := x.users[uid]; u != nil {
		return u.Public()
	}
	return "?"
}

// realName is the login name, for admin exports.
func (x *Exchange) realName(uid int64) string {
	if u := x.users[uid]; u != nil {
		return u.Name
	}
	return "?"
}

func (u *User) Public() string {
	if u.Alias != "" {
		return u.Alias
	}
	return u.Name
}

// SetAnon turns anonymity on or off. While on, the user shows everywhere as a
// random alias (anon_xxxx), is listed on the leaderboard under it (without an
// id) and has no public trader page. Admin exports still use the real name.
func (x *Exchange) SetAnon(uid int64, on bool) error {
	u := x.users[uid]
	if u == nil || u.Admin {
		return errors.New("Admins can't be anonymous.")
	}
	if on == (u.Alias != "") {
		return nil
	}
	u.Alias = ""
	if on {
		for u.Alias == "" || x.byName[nameKey(u.Alias)] != nil || x.aliasTaken(u.Alias, uid) {
			b := make([]byte, 4)
			rand.Read(b)
			for i := range b {
				b[i] = 'a' + b[i]%26
			}
			u.Alias = "anon_" + string(b)
		}
	}
	x.dirty.List, x.dirty.Chat, x.dirty.News, x.dirty.Flips, x.dirty.Save = true, true, true, true, true
	x.dirty.Users[uid] = true // also refreshes the leaderboard
	for _, m := range x.st.Markets {
		x.dirty.Markets[m.ID] = true
	}
	return nil
}

func (x *Exchange) aliasTaken(a string, uid int64) bool {
	for id, u := range x.users {
		if id != uid && u.Alias == a {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------- series & markets

func (x *Exchange) CreateSeries(name string) (*Series, error) {
	name = strings.TrimSpace(name)
	if len(name) < 1 || len(name) > 60 {
		return nil, errors.New("Series names are 1–60 characters.")
	}
	for _, s := range x.st.Series {
		if strings.EqualFold(s.Name, name) {
			return nil, errors.New("A series with that name already exists.")
		}
	}
	s := &Series{ID: x.id(), Name: name, Created: x.Now()}
	x.st.Series = append([]*Series{s}, x.st.Series...) // new categories go on top
	x.series[s.ID] = s
	x.dirty.List, x.dirty.Save = true, true
	return s, nil
}

// MoveSeries moves a series one place up (dir < 0) or down in the display order.
func (x *Exchange) MoveSeries(id int64, dir int64) error {
	for i, s := range x.st.Series {
		if s.ID != id {
			continue
		}
		j := i + 1
		if dir < 0 {
			j = i - 1
		}
		if j < 0 || j >= len(x.st.Series) {
			return nil
		}
		x.st.Series[i], x.st.Series[j] = x.st.Series[j], x.st.Series[i]
		x.dirty.List, x.dirty.Save = true, true
		return nil
	}
	return errors.New("Unknown series.")
}

// DeleteSeries removes an empty series (rejected markets in it move to Other).
func (x *Exchange) DeleteSeries(id int64) error {
	if x.series[id] == nil {
		return errors.New("Unknown series.")
	}
	for _, m := range x.st.Markets {
		if m.SeriesID == id && m.Status != Rejected {
			return errors.New("Move or reject its markets first.")
		}
	}
	for _, m := range x.st.Markets {
		if m.SeriesID == id {
			m.SeriesID = 0
		}
	}
	for i, s := range x.st.Series {
		if s.ID == id {
			x.st.Series = append(x.st.Series[:i], x.st.Series[i+1:]...)
			break
		}
	}
	delete(x.series, id)
	x.dirty.List, x.dirty.Save = true, true
	return nil
}

func (x *Exchange) RenameSeries(id int64, name string) error {
	s := x.series[id]
	name = strings.TrimSpace(name)
	if s == nil {
		return errors.New("Unknown series.")
	}
	if len(name) < 1 || len(name) > 60 {
		return errors.New("Series names are 1–60 characters.")
	}
	s.Name = name
	x.dirty.List, x.dirty.Save = true, true
	return nil
}

// SeedLectures adds tomorrow's lecture series (Sydney time) and their markets,
// open for trading. A series that already exists only gets the markets it is
// missing (matched by question).
func (x *Exchange) SeedLectures(loc *time.Location) {
	x.dropSlides()
	day := x.Now().In(loc).AddDate(0, 0, 1)
	type mk struct {
		q, d              string
		kind              Kind
		max, tick, strike int64
		of                string // the count market it settles from
		over              int64
	}
	const qs = "Audience questions only; follow-ups count."
	markets := []mk{
		{"Number of questions", qs, Numeric, 0, 100, 0, "", 0},
		{"More than 35 questions?", "YES if 36 or more. " + qs, Binary, 100, 1, 0, "Number of questions", 35_00},
		{"Questions call, strike 40", "Pays $1 for every question above 40 (0 if 40 or fewer). " + qs, Call, 0, 100, 40_00, "Number of questions", 0},
		{"Questions put, strike 30", "Pays $1 for every question below 30 (0 if 30 or more). " + qs, Put, 0, 100, 30_00, "Number of questions", 0},
		{"Questions call, strike 35", "Pays $1 for every question above 35 (0 if 35 or fewer). " + qs, Call, 0, 100, 35_00, "Number of questions", 0},
		{"Questions put, strike 35", "Pays $1 for every question below 35 (0 if 35 or more). " + qs, Put, 0, 100, 35_00, "Number of questions", 0},
	}
	// The Tech Talk's question strikes sit 5 lower (fewer questions expected).
	techTalk := []mk{
		markets[0],
		{"More than 30 questions?", "YES if 31 or more. " + qs, Binary, 100, 1, 0, "Number of questions", 30_00},
		{"Questions call, strike 35", "Pays $1 for every question above 35 (0 if 35 or fewer). " + qs, Call, 0, 100, 35_00, "Number of questions", 0},
		{"Questions put, strike 25", "Pays $1 for every question below 25 (0 if 25 or more). " + qs, Put, 0, 100, 25_00, "Number of questions", 0},
		{"Questions call, strike 30", "Pays $1 for every question above 30 (0 if 30 or fewer). " + qs, Call, 0, 100, 30_00, "Number of questions", 0},
		{"Questions put, strike 30", "Pays $1 for every question below 30 (0 if 30 or more). " + qs, Put, 0, 100, 30_00, "Number of questions", 0},
	}
	for _, l := range []struct {
		name string
		h, m int // start time tomorrow; h < 0 means no start time
	}{{"Morning lecture", 11, 0}, {"Afternoon lecture", 13, 30}, {"Tech Talk", -1, 0}} {
		var s *Series
		for _, sr := range x.st.Series {
			if strings.EqualFold(sr.Name, l.name) {
				s = sr
			}
		}
		fresh := s == nil
		if s == nil {
			s = &Series{ID: x.id(), Name: l.name, Created: x.Now()}
			if l.h >= 0 {
				starts := time.Date(day.Year(), day.Month(), day.Day(), l.h, l.m, 0, 0, loc).UTC()
				s.Starts = &starts
			}
			x.st.Series = append(x.st.Series, s)
			x.series[s.ID] = s
			x.dirty.List, x.dirty.Save = true, true
		}
		defs := markets
		if l.name == "Tech Talk" {
			defs = techTalk
		}
		byQ := map[string]*Market{}
		for _, d := range defs {
			var m *Market
			for _, em := range x.st.Markets {
				if em.SeriesID == s.ID && strings.EqualFold(em.Question, d.q) {
					m = em
				}
			}
			if m == nil && byQ[d.of] != nil && byQ[d.of].Status != Open {
				continue // don't add new strikes to a lecture that's already settled
			}
			if m == nil {
				m = &Market{ID: x.id(), SeriesID: s.ID, Question: d.q, Description: d.d, Kind: d.kind,
					Min: 0, Max: d.max, Tick: d.tick, Strike: d.strike, Status: Open, Created: x.Now(), Bids: []*Order{}, Asks: []*Order{}}
				x.st.Markets = append(x.st.Markets, m)
				x.markets[m.ID] = m
				x.touchMarket(m)
			}
			byQ[d.q] = m
			// Link it (markets seeded before links existed get linked here too).
			if u := byQ[d.of]; u != nil && m.Of == 0 && m.Kind == d.kind {
				m.Of, m.Over = u.ID, d.over
				x.touchMarket(m)
			}
		}
		if m := byQ[defs[0].q]; fresh && m != nil {
			x.announce(m, 0) // one pop-up/push per new category, not one per market
		}
		if l.name == "Afternoon lecture" {
			const q = "Average exam score"
			found := false
			for _, m := range x.st.Markets {
				found = found || strings.EqualFold(m.Question, q) // in any series: the admin may move it
			}
			if !found {
				m := &Market{ID: x.id(), SeriesID: s.ID, Question: q, Kind: Numeric, Tick: 10, Status: Open, Created: x.Now(),
					Description: "Settles at the average (mean) exam score as a percentage (0–100), as announced by the lecturer or the course. Pays the score, e.g. 67.4 pays $67.40.",
					Bids:        []*Order{}, Asks: []*Order{}}
				x.st.Markets = append(x.st.Markets, m)
				x.markets[m.ID] = m
				x.touchMarket(m)
			}
		}
	}
}

// WordQuestion and WordDesc are a word market's question and resolution rule.
func WordQuestion(w string) string { return `Will the lecturer say "` + w + `"?` }
func WordDesc(w string) string {
	return `YES if the lecturer says "` + w + `" out loud during the lecture (any capitalisation; plurals and possessives count, other forms don't). Pays $1 if said, 0 otherwise.`
}

// ProposeWord adds a word strike to a series. Anyone can; it opens straight away.
func (x *Exchange) ProposeWord(uid, sid int64, word string) (*Market, error) {
	if x.users[uid] == nil {
		return nil, errors.New("Log in first.")
	}
	if x.series[sid] == nil {
		return nil, errors.New("Pick a lecture.")
	}
	w := strings.Join(strings.Fields(word), " ")
	if n := utf8.RuneCountInString(w); n < 2 || n > 40 {
		return nil, errors.New("Words are 2–40 characters.")
	}
	for _, r := range w {
		if !(r == ' ' || r == '-' || r == '\'' || r == '.' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z') {
			return nil, errors.New("Words can only use letters, numbers, spaces, - ' and .")
		}
	}
	for _, m := range x.st.Markets {
		if m.SeriesID == sid && m.Status != Rejected && strings.EqualFold(m.Word, w) {
			return nil, errors.New("That word is already listed.")
		}
	}
	m := x.addWord(sid, w)
	m.ProposerID = uid
	return m, nil
}

func (x *Exchange) addWord(sid int64, w string) *Market {
	m := &Market{ID: x.id(), SeriesID: sid, Question: WordQuestion(w), Description: WordDesc(w), Kind: Binary,
		Min: 0, Max: 100, Tick: 1, Word: w, Status: Open, Created: x.Now(), Bids: []*Order{}, Asks: []*Order{}}
	x.st.Markets = append(x.st.Markets, m)
	x.markets[m.ID] = m
	x.touchMarket(m)
	return m
}

// MarketSpec is what a proposal (or admin create) supplies.
type MarketSpec struct {
	SeriesID    int64  `json:"seriesId"`
	Question    string `json:"question"`
	Description string `json:"description"`
	Kind        Kind   `json:"kind"`
	Min         int64  `json:"min"`
	Max         int64  `json:"max"`
	Tick        int64  `json:"tick"`
	Strike      int64  `json:"strike"` // options
	// The multiplier (0 = 1; not for BINARY): Tick, Strike, Min and Max are
	// already × this, as in Market.
	Mult int64 `json:"mult"`
	Of   int64 `json:"of"` // straddles only: the NUMERIC market it settles from
	// A NUMERIC market is bounded to Min..Max if Max > Min, else unbounded.
	// Binary markets are always 0..100 and options are never bounded.
}

// MaxTick caps the tick size (cents) of a proposed market as quoted, before its
// multiplier. MaxAdminTick caps what a tick is worth, multiplier included, both
// there and when the admin edits a market's tick.
const (
	MaxTick      = 10_00
	MaxAdminTick = 100_00
	MaxMult      = 100
)

// Propose adds a market. It opens straight away; no approval needed.
func (x *Exchange) Propose(uid int64, sp MarketSpec) (*Market, error) {
	u := x.users[uid]
	if u == nil {
		return nil, errors.New("Log in first.")
	}
	q := strings.TrimSpace(sp.Question)
	if n := len([]rune(q)); n < 5 || n > 200 {
		return nil, errors.New("The question should be 5–200 characters.")
	}
	d := strings.TrimSpace(sp.Description)
	if len([]rune(d)) > 1000 {
		return nil, errors.New("The description is limited to 1000 characters.")
	}
	if sp.SeriesID != 0 && x.series[sp.SeriesID] == nil {
		return nil, errors.New("Unknown series.")
	}
	if sp.Kind == Binary || sp.Mult == 1 {
		sp.Mult = 0
	}
	if sp.Mult < 0 || sp.Mult > MaxMult {
		return nil, fmt.Errorf("The multiplier must be a whole number from 1 to %d.", MaxMult)
	}
	if sp.Kind != Binary {
		mult := max(sp.Mult, 1)
		if sp.Tick > MaxTick*mult {
			return nil, errors.New("The tick size is capped at $10.")
		}
		if sp.Tick > MaxAdminTick {
			return nil, errors.New("Tick × multiplier is capped at $100.")
		}
		if sp.Tick%mult != 0 { // prices are shown to 2 decimals
			return nil, errors.New("The tick size must be a multiple of 0.01.")
		}
	}
	switch sp.Kind {
	case Binary:
		sp.Min, sp.Max, sp.Tick = 0, 100, 1
	case Numeric:
		if sp.Tick <= 0 {
			return nil, errors.New("Enter a tick size.")
		}
		if sp.Max <= sp.Min {
			sp.Min, sp.Max = 0, 0
		} else if sp.Min%sp.Tick != 0 || sp.Max%sp.Tick != 0 || abs(sp.Min) > MaxPrice || abs(sp.Max) > MaxPrice {
			return nil, errors.New("The bounds must be on the tick.")
		}
	case Call, Put:
		if sp.Tick <= 0 || sp.Strike%sp.Tick != 0 || abs(sp.Strike) > MaxPrice {
			return nil, errors.New("Options need a tick size, with the strike on the tick.")
		}
		sp.Min, sp.Max = 0, 0
	case Straddle:
		if !u.Admin {
			return nil, errors.New("Only the admin can create straddles.")
		}
		if sp.Tick <= 0 || sp.Strike%sp.Tick != 0 || abs(sp.Strike) > MaxPrice {
			return nil, errors.New("Straddles need a tick size, with the strike on the tick.")
		}
		if b := x.markets[sp.Of]; b == nil || b.Kind != Numeric || b.Status == Settled || b.Status == Rejected {
			return nil, errors.New("Pick a live number market for the straddle to settle from.")
		}
		sp.Min, sp.Max = 0, 0
	default:
		return nil, errors.New("Unknown market type.")
	}
	if sp.Kind != Call && sp.Kind != Put && sp.Kind != Straddle {
		sp.Strike = 0
	}
	if sp.Kind != Straddle {
		sp.Of = 0
	}
	m := &Market{ID: x.id(), SeriesID: sp.SeriesID, Question: q, Description: d, Kind: sp.Kind,
		Min: sp.Min, Max: sp.Max, Tick: sp.Tick, Strike: sp.Strike, Mult: sp.Mult, Of: sp.Of, Status: Open, ProposerID: uid, Created: x.Now(),
		Bids: []*Order{}, Asks: []*Order{}}
	x.st.Markets = append(x.st.Markets, m)
	x.markets[m.ID] = m
	x.touchMarket(m)
	x.announce(m, uid)
	return m, nil
}

// Edit lets the admin fix a market's text, series or tick size (0 keeps the tick).
func (x *Exchange) Edit(mid int64, question, description string, seriesID, tick int64) error {
	m := x.markets[mid]
	if m == nil {
		return errors.New("Unknown market.")
	}
	q := strings.TrimSpace(question)
	if n := len([]rune(q)); n < 5 || n > 200 {
		return errors.New("The question should be 5–200 characters.")
	}
	if len([]rune(strings.TrimSpace(description))) > 1000 {
		return errors.New("The resolution criteria are limited to 1000 characters.")
	}
	if seriesID != 0 && x.series[seriesID] == nil {
		return errors.New("Unknown series.")
	}
	if tick != 0 && tick != m.Tick {
		if m.Kind == Binary {
			return errors.New("Yes / No markets always trade in 1¢ ticks.")
		}
		if tick < 1 || tick > MaxAdminTick {
			return errors.New("The tick size must be between $0.01 and $100.")
		}
		if m.Strike%tick != 0 {
			return errors.New("The strike must be on the new tick size.")
		}
		for _, o := range append(append([]*Order{}, m.Bids...), m.Asks...) {
			if o.Price%tick != 0 {
				return errors.New("Some resting orders aren't on the new tick; cancel them first.")
			}
		}
		m.Tick = tick
	}
	m.Question, m.Description, m.SeriesID = q, strings.TrimSpace(description), seriesID
	x.touchMarket(m)
	return nil
}

// Action applies an admin lifecycle action to one market.
//
//	approve  PROPOSED -> OPEN
//	reject   PROPOSED -> REJECTED; any other state -> REJECTED (voided: orders
//	         cancelled, every position on it counts as zero P&L)
//	accept   settle at the resolution being voted on
//	deny     throw out the resolution being voted on
//	auction  PENDING/OPEN/CLOSED -> AUCTION (ends at `ends` if given; resting orders stay)
//	open     PENDING/CLOSED -> OPEN; AUCTION -> uncross, then OPEN
//	close    AUCTION/OPEN -> CLOSED (all orders cancelled)
//	settle   any live state -> SETTLED at value (orders cancelled)
//	mask     SETTLED/REJECTED: show its prices, result and P&L as ***; unmask undoes it
func (x *Exchange) Action(mid int64, action string, value int64, ends *time.Time) error {
	m := x.markets[mid]
	if m == nil {
		return errors.New("Unknown market.")
	}
	bad := fmt.Errorf("Can't %s a market that is %s.", action, strings.ToLower(string(m.Status)))
	switch action {
	case "approve":
		if m.Status != Proposed {
			return bad
		}
		m.Status = Open
		x.announce(m, m.ProposerID)
	case "announce": // re-send the new-market pop-up and push to everyone
		if m.Status != Open {
			return bad
		}
		x.announce(m, 0)
	case "reject":
		if m.Status == Rejected {
			return bad
		}
		x.clearBook(m)
		x.voidVoting(m)
		m.Status, m.Settle, m.AuctionEnds = Rejected, nil, nil
		x.touchHolders(m)
	case "accept", "deny":
		r := m.voting()
		if r == nil {
			return errors.New("There's no resolution being voted on.")
		}
		if action == "deny" {
			r.Status = ResDisputed
			break
		}
		r.Status = ResAffirmed
		return x.Action(m.ID, "settle", r.Value, nil)
	case "auction":
		if m.Status != Pending && m.Status != Open && m.Status != Closed {
			return bad
		}
		if ends != nil && !ends.After(x.Now()) {
			return errors.New("The auction end must be in the future.")
		}
		m.Status = Auction
		m.AuctionEnds = ends
	case "open":
		switch m.Status {
		case Pending, Closed:
		case Auction:
			x.uncross(m)
		default:
			return bad
		}
		m.Status = Open
		m.AuctionEnds = nil
	case "close":
		if m.Status != Open && m.Status != Auction {
			return bad
		}
		x.clearBook(m)
		m.Status = Closed
		m.AuctionEnds = nil
	case "settle":
		if m.Status == Proposed || m.Status == Rejected {
			return bad
		}
		v0 := value
		value, err := payoff(m, value)
		if err != nil {
			return err
		}
		x.voidVoting(m)
		result := v0
		x.clearBook(m)
		v := value
		m.Settle = &v
		m.Status = Settled
		m.AuctionEnds = nil
		x.touchHolders(m)
		// Settle (or re-settle) the markets linked to this one from the same result.
		if m.Kind == Numeric {
			for _, d := range x.st.Markets {
				if d.Of != m.ID || d.Status == Proposed || d.Status == Rejected {
					continue
				}
				r := result
				if d.Kind == Binary {
					r = 0
					if result > d.Over*max(m.Mult, 1) {
						r = 100
					}
				} else { // into the linked market's price units
					r = result * max(d.Mult, 1) / max(m.Mult, 1)
				}
				x.Action(d.ID, "settle", r, nil)
			}
		}
	case "mask", "unmask":
		if m.Status != Settled && m.Status != Rejected {
			return bad
		}
		m.Masked = action == "mask"
		x.touchHolders(m)
	default:
		return errors.New("Unknown action.")
	}
	x.touchMarket(m)
	return nil
}

// SetMult changes a live market's multiplier, for the admin or a Settler.
// Prices look the same as before but are worth more or less: resting orders,
// past trades and open positions (so everyone's P&L here) are all rescaled.
func (x *Exchange) SetMult(uid, mid, mult int64) error {
	if u := x.users[uid]; u == nil || !u.Admin && !u.Settler {
		return errors.New("You can't change multipliers.")
	}
	m := x.markets[mid]
	if m == nil {
		return errors.New("Unknown market.")
	}
	if m.Kind == Binary {
		return errors.New("Yes / No markets have no multiplier.")
	}
	if m.Status == Proposed || m.Status == Rejected || m.Status == Settled {
		return fmt.Errorf("Can't change a market that is %s.", strings.ToLower(string(m.Status)))
	}
	if mult < 1 || mult > MaxMult {
		return fmt.Errorf("The multiplier must be a whole number from 1 to %d.", MaxMult)
	}
	old := max(m.Mult, 1)
	if mult == old {
		return nil
	}
	if mult > old && m.Tick/old*mult > MaxAdminTick {
		return errors.New("Tick × multiplier is capped at $100.")
	}
	// Every stored price, checked first so that it's all or nothing.
	ps := []*int64{&m.Tick, &m.Strike, &m.Min, &m.Max}
	users := map[int64]bool{}
	for _, o := range append(append([]*Order{}, m.Bids...), m.Asks...) {
		ps = append(ps, &o.Price)
		users[o.UserID] = true
	}
	for _, t := range x.st.Trades {
		if t.MarketID == mid {
			ps = append(ps, &t.Price)
			users[t.BuyerID], users[t.SellerID] = true, true
		}
	}
	for _, r := range x.st.RFQs {
		if r.MarketID != mid {
			continue
		}
		ps = append(ps, &r.Tick, &r.Price)
		if r.Bid != nil {
			ps = append(ps, r.Bid)
		}
		if r.Ask != nil {
			ps = append(ps, r.Ask)
		}
		users[r.From], users[r.To] = true, true
	}
	for _, p := range ps {
		if *p%old != 0 {
			return errors.New("Some prices here are finer than 0.01, so they can't be rescaled.")
		}
		if abs(*p/old*mult) > MaxPrice {
			return errors.New("Some prices here would be too large with that multiplier.")
		}
	}
	for _, p := range ps {
		*p = *p / old * mult
	}
	for _, r := range m.Resolutions {
		r.Value = r.Value * mult / old
	}
	scaled := func(p *int64) *int64 {
		if p == nil {
			return nil
		}
		return ptr(*p * mult / old)
	}
	qs := x.st.Quotes[mid]
	for i := range qs {
		qs[i].Bid, qs[i].Ask = scaled(qs[i].Bid), scaled(qs[i].Ask)
	}
	m.Mult = mult
	if mult == 1 {
		m.Mult = 0
	}
	for _, r := range x.st.RFQs {
		if r.MarketID == mid {
			r.Mult = m.Mult
		}
	}
	// Rebuild what is worked out from the trades.
	for _, pos := range []map[pkey]*Position{x.pos, x.rpos} {
		for k := range pos {
			if k.mid == mid {
				delete(pos, k)
			}
		}
	}
	delete(x.mtrades, mid)
	delete(x.last, mid)
	delete(x.volume, mid)
	for _, t := range x.st.Trades {
		if t.MarketID == mid {
			x.applyTrade(t)
		}
	}
	if OrderLog != nil {
		fmt.Fprintf(OrderLog, "%s mult %s m%d %d -> %d\n", x.Now().UTC().Format("2006-01-02T15:04:05.000"), x.realName(uid), mid, old, mult)
	}
	for id := range users {
		x.touchUser(id)
	}
	x.touchMarket(m)
	return nil
}

// CheckMult refuses a command whose prices were worked out with a multiplier
// (0: not given) that the market no longer has.
func (x *Exchange) CheckMult(mid, mult int64) error {
	if m := x.markets[mid]; m != nil && mult != 0 && mult != max(m.Mult, 1) {
		return errors.New("The multiplier just changed. Check the market and try again.")
	}
	return nil
}

func (x *Exchange) voidVoting(m *Market) {
	for _, r := range m.Resolutions {
		if r.Status == ResVoting {
			r.Status = ResVoid
		}
	}
}

func (x *Exchange) touchHolders(m *Market) {
	for _, ps := range []map[pkey]*Position{x.pos, x.rpos} {
		for k := range ps {
			if k.mid == m.ID {
				x.touchUser(k.uid)
			}
		}
	}
}

// PnL is a position's profit at the market's mark; zero on a voided (rejected) market.
func (x *Exchange) PnL(p *Position, m *Market) float64 {
	if m.Status == Rejected {
		return 0
	}
	return float64(p.Cash) + float64(p.Qty)*x.Mark(m)
}

// payoff turns a settlement input into the price a contract pays. Options are
// settled with the result; the payoff is worked out here.
func payoff(m *Market, value int64) (int64, error) {
	if err := m.inBounds(value); err != nil {
		return 0, err
	}
	switch m.Kind {
	case Call:
		value = max(value-m.Strike, 0)
	case Put:
		value = max(m.Strike-value, 0)
	case Straddle:
		value = abs(value - m.Strike)
	}
	if m.Kind != Binary && abs(value) > MaxPrice {
		return 0, errors.New("That settlement value is too large.")
	}
	if m.Kind == Binary && value != 0 && value != 100 {
		return 0, errors.New("Binary markets settle YES or NO.")
	}
	return value, nil
}

// bounded says whether a NUMERIC market has a fixed range (e.g. a 0–5 rating).
func (m *Market) bounded() bool { return m.Kind == Numeric && m.Max > m.Min }

// inBounds refuses prices and results outside a bounded market's range.
func (m *Market) inBounds(vs ...int64) error {
	for _, v := range vs {
		if m.bounded() && (v < m.Min || v > m.Max) {
			return fmt.Errorf("This market runs from %s to %s.", FmtPrice(m, m.Min), FmtPrice(m, m.Max))
		}
	}
	return nil
}

// Counted says whether a market has a live counter: a NUMERIC count that
// other markets settle from (number of questions, number of slides).
func (x *Exchange) Counted(m *Market) bool {
	if m.Kind != Numeric {
		return false
	}
	for _, d := range x.st.Markets {
		if d.Of == m.ID && d.Kind != Straddle {
			return true
		}
	}
	return false
}

// Bump moves a market's live counter by +1 or -1. Anyone logged in can.
func (x *Exchange) Bump(uid, mid, delta int64) error {
	m := x.markets[mid]
	if x.users[uid] == nil {
		return errors.New("Log in first.")
	}
	if m == nil || !x.Counted(m) {
		return errors.New("This market has no counter.")
	}
	if m.Status == Settled || m.Status == Rejected {
		return errors.New("This market is closed.")
	}
	if delta != 1 && delta != -1 {
		return errors.New("Count up or down by one.")
	}
	if m.Count+delta < 0 {
		return errors.New("The count is already 0.")
	}
	m.Count += delta
	m.CountLog = append(m.CountLog, &CountHit{uid, delta, x.Now()})
	if n := len(m.CountLog); n > MaxCountLog {
		m.CountLog = m.CountLog[n-MaxCountLog:]
	}
	x.touchMarket(m)
	return nil
}

func (m *Market) voting() *Resolution {
	if n := len(m.Resolutions); n > 0 && m.Resolutions[n-1].Status == ResVoting {
		return m.Resolutions[n-1]
	}
	return nil
}

// ProposeResolution puts a result up for a vote; the proposer affirms it.
func (x *Exchange) ProposeResolution(uid, mid int64, value int64) error {
	m := x.markets[mid]
	if m == nil {
		return errors.New("Unknown market.")
	}
	if m.Status == Proposed || m.Status == Rejected || m.Status == Settled {
		return fmt.Errorf("Can't resolve a market that is %s.", strings.ToLower(string(m.Status)))
	}
	if u := x.markets[m.Of]; u != nil {
		return fmt.Errorf("This settles automatically from \"%s\": propose the result there.", u.Question)
	}
	if r := m.voting(); r != nil && len(r.Affirm)+len(r.Dispute) == 0 {
		m.Resolutions = m.Resolutions[:len(m.Resolutions)-1] // abandoned: nobody's voting for or against it
	}
	if m.voting() != nil {
		return errors.New("A resolution is already being voted on; affirm or dispute it.")
	}
	if _, err := payoff(m, value); err != nil {
		return err
	}
	m.Resolutions = append(m.Resolutions, &Resolution{ID: x.id(), ProposerID: uid, Value: value, Status: ResVoting,
		Affirm: []int64{uid}, Dispute: []int64{}, Created: x.Now()})
	x.touchMarket(m)
	return nil
}

// SettleAlone settles a live market at once, without a vote, for a trader with
// the Settler flag. It's kept as an affirmed resolution, so the market shows
// who settled it. Correcting a settled market is left to the admin.
func (x *Exchange) SettleAlone(uid, mid int64, value int64) error {
	if u := x.users[uid]; u == nil || !u.Settler {
		return errors.New("You can't settle markets on your own.")
	}
	m := x.markets[mid]
	if m == nil {
		return errors.New("Unknown market.")
	}
	if m.Status == Proposed || m.Status == Rejected || m.Status == Settled {
		return fmt.Errorf("Can't settle a market that is %s.", strings.ToLower(string(m.Status)))
	}
	if u := x.markets[m.Of]; u != nil {
		return fmt.Errorf("This settles automatically from \"%s\": settle it there.", u.Question)
	}
	if _, err := payoff(m, value); err != nil {
		return err
	}
	x.voidVoting(m)
	m.Resolutions = append(m.Resolutions, &Resolution{ID: x.id(), ProposerID: uid, Value: value, Status: ResAffirmed,
		Affirm: []int64{uid}, Dispute: []int64{}, Created: x.Now()})
	return x.Action(m.ID, "settle", value, nil)
}

// VoteResolution affirms or disputes the market's open resolution. Voting the
// same way again takes the vote back; voting the other way switches it.
func (x *Exchange) VoteResolution(uid, mid int64, affirm bool) error {
	m := x.markets[mid]
	if m == nil {
		return errors.New("Unknown market.")
	}
	r := m.voting()
	if r == nil {
		return errors.New("There's no resolution to vote on.")
	}
	mine, other := &r.Affirm, &r.Dispute
	if !affirm {
		mine, other = other, mine
	}
	had := slices.Contains(*mine, uid)
	*mine = slices.DeleteFunc(*mine, func(id int64) bool { return id == uid })
	*other = slices.DeleteFunc(*other, func(id int64) bool { return id == uid })
	if !had {
		*mine = append(*mine, uid)
	}
	switch {
	case len(r.Affirm)+len(r.Dispute) == 0: // everyone took their vote back
		m.Resolutions = m.Resolutions[:len(m.Resolutions)-1]
	case len(r.Affirm) >= VotesNeeded:
		r.Status = ResAffirmed
		return x.Action(m.ID, "settle", r.Value, nil)
	case len(r.Dispute) >= VotesNeeded:
		r.Status = ResDisputed
	}
	x.touchMarket(m)
	return nil
}

// SeriesAction applies an action to every market in a series where it applies.
func (x *Exchange) SeriesAction(sid int64, action string, ends *time.Time) (int, error) {
	if x.series[sid] == nil {
		return 0, errors.New("Unknown series.")
	}
	if action != "open" && action != "close" && action != "auction" {
		return 0, errors.New("Unknown action.")
	}
	n := 0
	for _, m := range x.st.Markets {
		if m.SeriesID == sid && x.Action(m.ID, action, 0, ends) == nil {
			n++
		}
	}
	if n == 0 {
		return 0, errors.New("No markets in this series can do that right now.")
	}
	return n, nil
}

func (x *Exchange) clearBook(m *Market) {
	for _, o := range append(append([]*Order{}, m.Bids...), m.Asks...) {
		x.removeOrder(o)
	}
}

// ---------------------------------------------------------------- orders

type OrderReq struct {
	MarketID    int64      `json:"marketId"`
	Side        Side       `json:"side"`
	Price       int64      `json:"price"`
	Qty         int64      `json:"qty"`
	AuctionOnly bool       `json:"auctionOnly"`
	Expires     *time.Time `json:"expires"`
	ClientID    string     `json:"clientId"`
	TIF         string     `json:"tif"`      // "" or "GTC": rests; "IOC": whatever doesn't fill now is cancelled
	PostOnly    bool       `json:"postOnly"` // refuse it if it would trade on arrival
}

type OrderResult struct {
	OrderID   int64 `json:"orderId"`
	Filled    int64 `json:"filled"`
	Remaining int64 `json:"remaining"` // resting on the book (0 for IOC)
	// Implied is how much of Filled traded in a spread's two legs on arrival.
	Implied int64 `json:"implied,omitempty"`
}

func (x *Exchange) PlaceOrder(uid int64, r OrderReq) (*OrderResult, error) {
	m := x.markets[r.MarketID]
	switch {
	case x.users[uid] == nil:
		return nil, errors.New("Log in first.")
	case m == nil:
		return nil, errors.New("Unknown market.")
	case m.Status != Open && m.Status != Auction:
		return nil, errors.New("This market isn't trading right now.")
	case r.AuctionOnly && m.Status != Auction:
		return nil, errors.New("Auction-only orders can only be placed during the auction.")
	case r.Side != Buy && r.Side != Sell:
		return nil, errors.New("Side must be BUY or SELL.")
	case r.Qty < 1 || r.Qty > MaxQty:
		return nil, fmt.Errorf("Quantity must be 1–%d.", MaxQty)
	case m.Kind == Binary && (r.Price < 0 || r.Price > 100):
		return nil, errors.New("Price must be between 0¢ and 100¢.")
	case abs(r.Price) > MaxPrice:
		return nil, errors.New("That price is too large.")
	case r.Price%m.Tick != 0:
		return nil, fmt.Errorf("Price must be a multiple of %s.", FmtPrice(m, m.Tick))
	case r.Expires != nil && !r.Expires.After(x.Now()):
		return nil, errors.New("The expiry must be in the future.")
	case len(r.ClientID) > 64:
		return nil, errors.New("clientId is at most 64 characters.")
	case r.TIF != "" && r.TIF != "GTC" && r.TIF != "IOC":
		return nil, errors.New(`tif must be "GTC" or "IOC".`)
	case r.TIF == "IOC" && (r.PostOnly || m.Status == Auction):
		return nil, errors.New("IOC can't be post-only or go in an auction.")
	}
	if err := m.inBounds(r.Price); err != nil {
		return nil, err
	}
	if r.PostOnly {
		if book := opposite(m, r.Side); len(book) > 0 && m.Status == Open && crosses(&Order{Side: r.Side, Price: r.Price}, book[0].Price) {
			return nil, errors.New("Post-only order would trade.")
		}
		at := &Order{Side: r.Side, Price: r.Price}
		_, _, in, ok := x.implied(m, r.Side)
		if out, ok2 := x.impliedOut(m, r.Side); ok && crosses(at, in) || ok2 && m.Status == Open && crosses(at, out) {
			return nil, errors.New("Post-only order would trade with an implied price.")
		}
	}
	if x.restingCount(uid) >= MaxRestingOrders {
		return nil, fmt.Errorf("You already have %d open orders.", MaxRestingOrders)
	}
	if err := x.orderRoom(uid, 1); err != nil {
		return nil, err
	}
	// Position limit: see room.
	if room := x.room(uid, m, r.Side); r.Qty > room {
		verb := "buy"
		if r.Side == Sell {
			verb = "sell"
		}
		return nil, fmt.Errorf("Position limit is ±%d: you can %s at most %d more here (counting your position and open orders; at most %d open on a side).", x.Limit(uid, m.ID), verb, max(room, 0), x.Limit(uid, m.ID))
	}
	o := &Order{ID: x.id(), UserID: uid, MarketID: m.ID, Side: r.Side, Price: r.Price, Qty: r.Qty,
		Remaining: r.Qty, AuctionOnly: r.AuctionOnly, Created: x.Now(), ClientID: r.ClientID}
	if r.Expires != nil {
		t := r.Expires.UTC()
		o.Expires = &t
	}
	// No wash trading: refuse any order that crosses one of your own resting
	// orders (it would trade with you now, or in the uncross).
	for _, op := range opposite(m, o.Side) {
		if op.UserID == uid && crosses(o, op.Price) {
			return nil, errors.New("This order would trade with one of your own orders.")
		}
	}
	if m.Status == Auction {
		x.addOrder(m, o)
		x.touchMarket(m)
		x.touchUser(uid)
		return &OrderResult{OrderID: o.ID, Remaining: o.Remaining}, nil
	}
	var implied int64
	for o.Remaining > 0 {
		book := opposite(m, o.Side)
		direct := len(book) > 0 && crosses(o, book[0].Price)
		// Best price first; at the same price, real orders before implied ones.
		if _, _, p, ok := x.implied(m, o.Side); ok && (!direct || better(o.Side, p, book[0].Price)) {
			if q := x.fillImplied(m, o, nil); q > 0 {
				implied += q
				continue
			}
		}
		if !direct {
			break
		}
		rest := book[0]
		fill := min(o.Remaining, rest.Remaining)
		x.fill(m, o, rest, rest.Price, fill, o.Side)
	}
	x.logOrder("place", o)
	x.placed[uid] = append(x.placed[uid], o.Created)
	if o.Remaining > 0 {
		x.addOrder(m, o)
		x.crossImplied(m, o)
	}
	filled := o.Qty - o.Remaining
	if o.Remaining > 0 && r.TIF == "IOC" {
		book := &m.Bids
		if o.Side == Sell {
			book = &m.Asks
		}
		*book = slices.DeleteFunc(*book, func(b *Order) bool { return b == o })
		delete(x.orders, o.ID)
		o.Remaining = 0
	}
	x.touchMarket(m)
	x.touchUser(uid)
	return &OrderResult{OrderID: o.ID, Filled: filled, Remaining: o.Remaining, Implied: implied}, nil
}

// Replace swaps one of uid's resting orders for a new price and size in one
// step. Same price and a smaller size just shrinks it in place (it keeps its
// queue spot and doesn't count toward the order rate). Otherwise the old
// order is pulled and a new one placed (new id, back of the queue); if the new
// one is refused, the old one stays exactly as it was.
func (x *Exchange) Replace(uid, oid, price, qty int64, expires *time.Time, clientID string) (*OrderResult, error) {
	o := x.orders[oid]
	if o == nil || o.UserID != uid {
		return nil, errors.New("That order is no longer open.")
	}
	m := x.markets[o.MarketID]
	if clientID == "" {
		clientID = o.ClientID
	}
	if price == o.Price && qty >= 1 && qty <= o.Remaining && expires == nil {
		o.Remaining = qty
		o.ClientID = clientID
		x.logOrder("amend", o)
		x.touchMarket(m)
		x.touchUser(uid)
		return &OrderResult{OrderID: o.ID, Remaining: o.Remaining}, nil
	}
	if expires == nil {
		expires = o.Expires
	}
	book := &m.Bids
	if o.Side == Sell {
		book = &m.Asks
	}
	at := slices.Index(*book, o)
	*book = slices.Delete(*book, at, at+1)
	delete(x.orders, o.ID)
	res, err := x.PlaceOrder(uid, OrderReq{MarketID: m.ID, Side: o.Side, Price: price, Qty: qty, AuctionOnly: o.AuctionOnly, Expires: expires, ClientID: clientID})
	if err != nil {
		*book = slices.Insert(*book, at, o)
		x.orders[o.ID] = o
		return nil, err
	}
	x.logOrder("replaced", o)
	return res, nil
}

func crosses(o *Order, p int64) bool {
	if o.Side == Buy {
		return o.Price >= p
	}
	return o.Price <= p
}

func opposite(m *Market, s Side) []*Order {
	if s == Buy {
		return m.Asks
	}
	return m.Bids
}

// Say posts a message in the global chat; mid is the market page it was
// sent from (0 for none).
func (x *Exchange) Say(uid, mid int64, text string) error {
	if x.markets[mid] == nil {
		mid = 0
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return errors.New("Type a message.")
	}
	if utf8.RuneCountInString(text) > MaxChatLen {
		return fmt.Errorf("Messages are limited to %d characters.", MaxChatLen)
	}
	cs := append(x.st.Lobby, &ChatMsg{ID: x.id(), UserID: uid, MarketID: mid, Text: text, Time: x.Now()})
	if len(cs) > MaxChat {
		cs = cs[len(cs)-MaxChat:]
	}
	x.st.Lobby = cs
	x.dirty.Chat, x.dirty.Save = true, true
	return nil
}

// ReactTo toggles uid's emoji reaction on chat message cid.
func (x *Exchange) ReactTo(uid, cid int64, emoji string) error {
	if !slices.Contains(Emojis, emoji) {
		return errors.New("Unknown reaction.")
	}
	var c *ChatMsg
	for _, m := range x.st.Lobby {
		if m.ID == cid {
			c = m
		}
	}
	if c == nil {
		return errors.New("That message is gone.")
	}
	i := slices.IndexFunc(c.Reacts, func(r *React) bool { return r.Emoji == emoji })
	if i < 0 {
		c.Reacts = append(c.Reacts, &React{Emoji: emoji, Users: []int64{uid}})
	} else if r := c.Reacts[i]; slices.Contains(r.Users, uid) {
		r.Users = slices.DeleteFunc(r.Users, func(u int64) bool { return u == uid })
		if len(r.Users) == 0 {
			c.Reacts = slices.Delete(c.Reacts, i, i+1)
		}
	} else {
		r.Users = append(r.Users, uid)
	}
	x.dirty.Chat, x.dirty.Save = true, true
	return nil
}

// Limit is uid's position limit in market mid: the same for everyone.
func (x *Exchange) Limit(uid, mid int64) int64 { return MaxPosition }

// room is how many more lots uid may add on side s in m: even if every open
// order on that side fills, the position stays within the limit, and the open
// orders on a side never total more than the limit, whatever the position.
func (x *Exchange) room(uid int64, m *Market, s Side) int64 {
	var q int64
	if p := x.pos[pkey{uid, m.ID}]; p != nil {
		q = p.Qty
	}
	book := m.Bids
	if s == Sell {
		q, book = -q, m.Asks
	}
	q = max(q, 0) // a position the other way doesn't free up extra room
	for _, o := range book {
		if o.UserID == uid {
			q += o.Remaining
		}
	}
	return x.Limit(uid, m.ID) - q
}

func (x *Exchange) restingCount(uid int64) int {
	n := 0
	for _, o := range x.orders {
		if o.UserID == uid {
			n++
		}
	}
	return n
}

// addOrder inserts into the book after every order with equal or better price.
func (x *Exchange) addOrder(m *Market, o *Order) {
	book := &m.Bids
	ahead := func(p int64) bool { return p >= o.Price }
	if o.Side == Sell {
		book = &m.Asks
		ahead = func(p int64) bool { return p <= o.Price }
	}
	i := sort.Search(len(*book), func(i int) bool { return !ahead((*book)[i].Price) })
	*book = append(*book, nil)
	copy((*book)[i+1:], (*book)[i:])
	(*book)[i] = o
	x.orders[o.ID] = o
}

// orderRoom reports whether uid may place n more orders this minute.
func (x *Exchange) orderRoom(uid int64, n int) error {
	cut := x.Now().Add(-time.Minute)
	ts := x.placed[uid]
	i := 0
	for i < len(ts) && !ts[i].After(cut) {
		i++
	}
	x.placed[uid] = ts[i:]
	if len(ts)-i+n > MaxOrdersPerMin {
		return fmt.Errorf("Too many orders: at most %d a minute.", MaxOrdersPerMin)
	}
	return nil
}

// OrderLog, if set, gets one line per order event (place, fill, cancel,
// expire), for spotting spoofing. Calls are serialised by the server mutex.
var OrderLog io.Writer

func (x *Exchange) logOrder(ev string, o *Order) {
	if OrderLog == nil {
		return
	}
	fmt.Fprintf(OrderLog, "%s %s %s m%d %s %d qty=%d rest=%d id=%d\n", x.Now().UTC().Format("2006-01-02T15:04:05.000"),
		ev, x.realName(o.UserID), o.MarketID, o.Side, o.Price, o.Qty, o.Remaining, o.ID)
}

func (x *Exchange) removeOrder(o *Order) {
	switch {
	case o.Remaining == 0:
		x.logOrder("filled", o)
	case o.Expires != nil && !x.Now().Before(*o.Expires):
		x.logOrder("expire", o)
	default:
		x.logOrder("cancel", o)
	}
	m := x.markets[o.MarketID]
	book := &m.Bids
	if o.Side == Sell {
		book = &m.Asks
	}
	for i, b := range *book {
		if b.ID == o.ID {
			*book = append((*book)[:i], (*book)[i+1:]...)
			break
		}
	}
	delete(x.orders, o.ID)
	x.touchUser(o.UserID)
	x.touchMarket(m)
}

// fill trades qty between an incoming/auction order a and resting order b.
func (x *Exchange) fill(m *Market, a, b *Order, price, qty int64, aggressor Side) {
	a.Remaining -= qty
	b.Remaining -= qty
	buyer, seller := a.UserID, b.UserID
	if a.Side == Sell {
		buyer, seller = seller, buyer
	}
	bo, so := a, b
	if a.Side == Sell {
		bo, so = b, a
	}
	t := &Trade{ID: x.id(), MarketID: m.ID, Price: price, Qty: qty, BuyerID: buyer, SellerID: seller, Aggressor: aggressor, Time: x.Now(), BuyOrder: bo.ID, SellOrder: so.ID}
	x.st.Trades = append(x.st.Trades, t)
	x.applyTrade(t)
	x.dirty.Trades = append(x.dirty.Trades, t)
	for _, o := range []*Order{a, b} {
		x.dirty.Fills = append(x.dirty.Fills, Fill{Seq: t.ID, OrderID: o.ID, ClientID: o.ClientID, MarketID: m.ID, Side: o.Side,
			Price: price, Qty: qty, Remaining: ptr(o.Remaining), Taker: aggressor != "" && o == a, Time: t.Time, userID: o.UserID})
	}
	for _, o := range []*Order{a, b} {
		if o.Remaining == 0 {
			if x.orders[o.ID] == o { // resting (an implied fill's half order isn't)
				x.removeOrder(o)
			}
		}
	}
	x.touchUser(buyer)
	x.touchUser(seller)
}

func (x *Exchange) applyTrade(t *Trade) {
	if t.RFQ {
		applyFill(rposition(x.rpos, t.BuyerID, t.MarketID), t.Qty, t.Price)
		applyFill(rposition(x.rpos, t.SellerID, t.MarketID), -t.Qty, t.Price)
		return
	}
	applyFill(x.position(t.BuyerID, t.MarketID), t.Qty, t.Price)
	applyFill(x.position(t.SellerID, t.MarketID), -t.Qty, t.Price)
	x.mtrades[t.MarketID] = append(x.mtrades[t.MarketID], t)
	x.last[t.MarketID] = t.Price
	x.volume[t.MarketID] += t.Qty
}

func (x *Exchange) position(uid, mid int64) *Position {
	k := pkey{uid, mid}
	p := x.pos[k]
	if p == nil {
		p = &Position{}
		x.pos[k] = p
	}
	return p
}

func rposition(ps map[pkey]*Position, uid, mid int64) *Position {
	k := pkey{uid, mid}
	if ps[k] == nil {
		ps[k] = &Position{}
	}
	return ps[k]
}

func applyFill(p *Position, signed, price int64) {
	q, nq := p.Qty, p.Qty+signed
	switch {
	case q == 0 || (q > 0) == (signed > 0):
		p.Avg = (p.Avg*float64(abs(q)) + float64(price*abs(signed))) / float64(abs(nq))
	case abs(signed) < abs(q):
	case nq == 0:
		p.Avg = 0
	default:
		p.Avg = float64(price)
	}
	p.Qty = nq
	p.Cash -= signed * price
}

func (x *Exchange) Cancel(uid, oid int64) error {
	o := x.orders[oid]
	if o == nil || (o.UserID != uid && !x.users[uid].Admin) {
		return errors.New("That order is no longer open.")
	}
	x.removeOrder(o)
	return nil
}

// CancelAll cancels the user's orders (in one market, or all with mid 0).
// A non-empty side limits it to that side, and a non-nil price to that price level.
func (x *Exchange) CancelAll(uid, mid int64, side Side, price *int64) int {
	n := 0
	for _, o := range x.sortedOrders() {
		if o.UserID == uid && (mid == 0 || o.MarketID == mid) && (side == "" || o.Side == side) && (price == nil || o.Price == *price) {
			x.removeOrder(o)
			n++
		}
	}
	return n
}

func (x *Exchange) sortedOrders() []*Order {
	os := make([]*Order, 0, len(x.orders))
	for _, o := range x.orders {
		os = append(os, o)
	}
	sort.Slice(os, func(i, j int) bool { return os[i].ID < os[j].ID })
	return os
}

// ---------------------------------------------------------------- auction

// Clearing returns the uncross price and volume: the price that trades the
// most, then leaves the smallest imbalance, then the middle of any tie.
func Clearing(m *Market) (price, vol int64, ok bool) {
	seen := map[int64]bool{}
	var cands []int64
	for _, o := range append(append([]*Order{}, m.Bids...), m.Asks...) {
		if !seen[o.Price] {
			seen[o.Price] = true
			cands = append(cands, o.Price)
		}
	}
	sort.Slice(cands, func(i, j int) bool { return cands[i] < cands[j] })
	bestImb := int64(math.MaxInt64)
	var tied []int64
	for _, p := range cands {
		var d, s int64
		for _, o := range m.Bids {
			if o.Price >= p {
				d += o.Remaining
			}
		}
		for _, o := range m.Asks {
			if o.Price <= p {
				s += o.Remaining
			}
		}
		v, imb := min(d, s), abs(d-s)
		switch {
		case v > vol || (v == vol && imb < bestImb):
			vol, bestImb, tied = v, imb, []int64{p}
		case v == vol && imb == bestImb:
			tied = append(tied, p)
		}
	}
	if vol == 0 {
		return 0, 0, false
	}
	return tied[len(tied)/2], vol, true
}

// uncross executes the auction at one price and drops unfilled auction-only orders.
func (x *Exchange) uncross(m *Market) {
	if p, vol, ok := Clearing(m); ok {
		for vol > 0 && len(m.Bids) > 0 && len(m.Asks) > 0 && m.Bids[0].Price >= p && m.Asks[0].Price <= p {
			b, a := m.Bids[0], m.Asks[0]
			q := min(vol, b.Remaining, a.Remaining)
			x.fill(m, b, a, p, q, "")
			vol -= q
		}
	}
	for _, o := range append(append([]*Order{}, m.Bids...), m.Asks...) {
		if o.AuctionOnly {
			x.removeOrder(o)
		}
	}
}

// Tick expires orders and ends timed auctions. Returns true if anything changed.
func (x *Exchange) Tick() bool {
	now := x.Now()
	changed := x.expireRFQs()
	changed = x.landFlips() || changed
	for _, o := range x.sortedOrders() {
		if o.Expires != nil && !now.Before(*o.Expires) {
			x.removeOrder(o)
			changed = true
		}
	}
	for _, m := range x.st.Markets {
		if m.Status == Auction && m.AuctionEnds != nil && !now.Before(*m.AuctionEnds) {
			_ = x.Action(m.ID, "open", 0, nil)
			changed = true
		}
	}
	return changed
}

// ---------------------------------------------------------------- helpers

func abs(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}

// FmtPrice renders a price the way the UI does (for error messages).
func FmtPrice(m *Market, c int64) string {
	if m.Kind == Binary {
		return fmt.Sprintf("%d¢", c)
	}
	s := fmt.Sprintf("%.2f", float64(c)/float64(100*max(m.Mult, 1)))
	s = strings.TrimSuffix(strings.TrimSuffix(s, "0"), ".0")
	return strings.TrimSuffix(s, ".")
}

// QuoteReq is a two-sided limit quote: bid at Theo-Spread/2 (rounded down to
// the tick) and ask at Theo+Spread/2 (rounded up), Qty on each side.
type QuoteReq struct {
	MarketID int64      `json:"marketId"`
	Theo     int64      `json:"theo"`
	Spread   int64      `json:"spread"`
	Qty      int64      `json:"qty"`
	Expires  *time.Time `json:"expires"`
}

type QuoteResult struct {
	Bid    int64        `json:"bid"`
	Ask    int64        `json:"ask"`
	Buy    *OrderResult `json:"buy"`
	Sell   *OrderResult `json:"sell"`
	Pulled int          `json:"pulled"`
}

func floorTo(v, t int64) int64 {
	r := v % t
	if r < 0 {
		r += t
	}
	return v - r
}

// Quote replaces the user's orders in a market with a bid and an ask around theo.
func (x *Exchange) Quote(uid int64, r QuoteReq) (*QuoteResult, error) {
	m := x.markets[r.MarketID]
	switch {
	case x.users[uid] == nil:
		return nil, errors.New("Log in first.")
	case m == nil:
		return nil, errors.New("Unknown market.")
	case m.Status != Open && m.Status != Auction:
		return nil, errors.New("This market isn't trading right now.")
	case r.Spread <= 0:
		return nil, errors.New("Spread must be positive.")
	case r.Qty < 1 || r.Qty > MaxQty:
		return nil, fmt.Errorf("Quantity must be 1–%d.", MaxQty)
	case abs(r.Theo) > MaxPrice || r.Spread > 2*MaxPrice:
		return nil, errors.New("That price is too large.")
	case r.Expires != nil && !r.Expires.After(x.Now()):
		return nil, errors.New("The expiry must be in the future.")
	}
	// Half the spread each side, widened out to the tick.
	bid := floorTo(2*r.Theo-r.Spread, 2*m.Tick) / 2
	ask := -floorTo(-2*r.Theo-r.Spread, 2*m.Tick) / 2
	if m.Kind == Binary {
		bid, ask = max(bid, 0), min(ask, 100)
	} else if m.bounded() {
		bid, ask = max(bid, m.Min), min(ask, m.Max)
	}
	if bid >= ask {
		return nil, errors.New("Spread is too tight for this market's tick.")
	}
	var q int64
	if p := x.pos[pkey{uid, m.ID}]; p != nil {
		q = p.Qty
	}
	if lim := x.Limit(uid, m.ID); r.Qty > lim-q || r.Qty > lim+q {
		return nil, fmt.Errorf("Position limit is ±%d: with your position of %d you can quote at most %d a side.", lim, q, max(lim-abs(q), 0))
	}
	mine := 0
	for _, o := range m.Bids {
		if o.UserID == uid {
			mine++
		}
	}
	for _, o := range m.Asks {
		if o.UserID == uid {
			mine++
		}
	}
	if x.restingCount(uid)-mine+2 > MaxRestingOrders {
		return nil, fmt.Errorf("You already have %d open orders.", MaxRestingOrders)
	}
	if err := x.orderRoom(uid, 2); err != nil {
		return nil, err
	}
	res := &QuoteResult{Bid: bid, Ask: ask, Pulled: x.CancelAll(uid, m.ID, "", nil)}
	var err error
	if res.Buy, err = x.PlaceOrder(uid, OrderReq{MarketID: m.ID, Side: Buy, Price: bid, Qty: r.Qty, Expires: r.Expires}); err != nil {
		return nil, err
	}
	if res.Sell, err = x.PlaceOrder(uid, OrderReq{MarketID: m.ID, Side: Sell, Price: ask, Qty: r.Qty, Expires: r.Expires}); err != nil {
		return res, err
	}
	return res, nil
}

// dropSlides voids every live "slides" market (removed Dec 11); settled ones stay.
func (x *Exchange) dropSlides() {
	for _, m := range x.st.Markets {
		q := strings.ToLower(m.Question)
		if (q == "number of slides" || q == "more than 15 slides?") && m.Status != Settled && m.Status != Rejected {
			x.Action(m.ID, "reject", 0, nil)
		}
	}
}
