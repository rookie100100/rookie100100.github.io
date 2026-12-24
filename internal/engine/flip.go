package engine

import (
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"time"
)

// Flip is a coin flip between two traders. One asks for a counterparty,
// picking a stake and a side; whoever takes it gets the other side, and the
// winner takes the loser's stake. Flips count in P&L but not in the
// equal-weighted P&L, trades or volume.
type Flip struct {
	ID      int64      `json:"id"`
	From    int64      `json:"from"`
	To      int64      `json:"to,omitempty"`
	Call    string     `json:"call"`  // From's side
	Stake   int64      `json:"stake"` // cents each
	Status  string     `json:"status"`
	Result  string     `json:"result,omitempty"`
	Created time.Time  `json:"created"`
	Lands   *time.Time `json:"lands,omitempty"` // when the coin comes down
}

const (
	Heads        = "HEADS"
	Tails        = "TAILS"
	FlipOpen     = "OPEN"     // waiting for a counterparty
	FlipFlipping = "FLIPPING" // taken; the coin is in the air
	FlipDone     = "DONE"
	MaxFlip      = 50                      // dollars a side, per flip
	FlipTime     = 2500 * time.Millisecond // in the air; the result isn't drawn until it lands
	flipFeed     = 20                      // finished flips sent to everyone
)

func (x *Exchange) flip(id int64) *Flip {
	for _, f := range x.st.Flips {
		if f.ID == id {
			return f
		}
	}
	return nil
}

func (x *Exchange) touchFlip(f *Flip) {
	x.dirty.Flips, x.dirty.Save = true, true
	x.touchUser(f.From)
	if f.To != 0 {
		x.touchUser(f.To)
	}
}

func (x *Exchange) canFlip(uid int64) error {
	if u := x.users[uid]; u == nil {
		return errors.New("Log in first.")
	} else if u.Admin {
		return errors.New("Admins can't flip.")
	}
	return nil
}

// RequestFlip offers a flip for dollars a side to whoever takes it first.
func (x *Exchange) RequestFlip(uid, dollars int64, call string) (*Flip, error) {
	if err := x.canFlip(uid); err != nil {
		return nil, err
	}
	if dollars < 1 || dollars > MaxFlip {
		return nil, fmt.Errorf("The stake must be $1–$%d.", MaxFlip)
	}
	if call != Heads && call != Tails {
		return nil, errors.New("Pick heads or tails.")
	}
	for _, f := range x.st.Flips {
		if f.From == uid && f.Status == FlipOpen {
			return nil, errors.New("You already have a flip waiting; cancel it first.")
		}
	}
	f := &Flip{ID: x.id(), From: uid, Call: call, Stake: dollars * 100, Status: FlipOpen, Created: x.Now()}
	x.st.Flips = append(x.st.Flips, f)
	x.touchFlip(f)
	return f, nil
}

// TakeFlip makes uid the counterparty and throws the coin.
func (x *Exchange) TakeFlip(uid, id int64) error {
	if err := x.canFlip(uid); err != nil {
		return err
	}
	f := x.flip(id)
	switch {
	case f == nil:
		return errors.New("That flip is gone.")
	case f.Status != FlipOpen:
		return errors.New("Someone else got there first.")
	case f.From == uid:
		return errors.New("You can't take your own flip.")
	}
	lands := x.Now().Add(FlipTime)
	f.To, f.Status, f.Lands = uid, FlipFlipping, &lands
	x.touchFlip(f)
	return nil
}

// CancelFlip withdraws a request nobody has taken.
func (x *Exchange) CancelFlip(uid, id int64) error {
	f := x.flip(id)
	if f == nil || f.From != uid {
		return errors.New("Unknown flip.")
	}
	if f.Status != FlipOpen {
		return errors.New("Too late: it's been taken.")
	}
	x.st.Flips = slices.DeleteFunc(x.st.Flips, func(g *Flip) bool { return g == f })
	x.touchFlip(f)
	return nil
}

// landFlips draws the result of every flip whose time in the air is up.
func (x *Exchange) landFlips() bool {
	now, changed := x.Now(), false
	for _, f := range x.st.Flips {
		if f.Status != FlipFlipping || now.Before(*f.Lands) {
			continue
		}
		b := make([]byte, 1)
		rand.Read(b)
		f.Result, f.Status, changed = Heads, FlipDone, true
		if b[0]&1 == 1 {
			f.Result = Tails
		}
		x.touchFlip(f)
		verb := "won"
		if f.pnl(f.From) < 0 {
			verb = "lost"
		}
		x.dirty.Notes = append(x.dirty.Notes, Note{f.From, fmt.Sprintf("🪙 You %s $%d", verb, f.Stake/100),
			"Coin flip against " + x.nameOf(f.To), fmt.Sprint("flip", f.ID), "#/"})
	}
	return changed
}

// pnl is what uid made on the flip, in cents (0 until it lands).
func (f *Flip) pnl(uid int64) int64 {
	if f.Status != FlipDone || (uid != f.From && uid != f.To) {
		return 0
	}
	if (uid == f.From) == (f.Result == f.Call) {
		return f.Stake
	}
	return -f.Stake
}

// FlipView is a flip as everyone sees it.
type FlipView struct {
	ID      int64      `json:"id"`
	From    string     `json:"from"`
	To      string     `json:"to,omitempty"`
	Call    string     `json:"call"`
	Stake   int64      `json:"stake"`
	Status  string     `json:"status"`
	Result  string     `json:"result,omitempty"`
	Created time.Time  `json:"created"`
	Lands   *time.Time `json:"lands,omitempty"`
}

func (x *Exchange) flipView(f *Flip) FlipView {
	v := FlipView{f.ID, x.nameOf(f.From), "", f.Call, f.Stake, f.Status, f.Result, f.Created, f.Lands}
	if f.To != 0 {
		v.To = x.nameOf(f.To)
	}
	return v
}

// FlipFeed is every live flip plus the last few to be thrown, newest request first.
func (x *Exchange) FlipFeed() []FlipView {
	done := []*Flip{}
	for _, f := range x.st.Flips {
		if f.Status == FlipDone {
			done = append(done, f)
		}
	}
	slices.SortStableFunc(done, func(a, b *Flip) int { return b.Lands.Compare(*a.Lands) })
	done = done[:min(len(done), flipFeed)]
	out := []FlipView{}
	for _, f := range slices.Backward(x.st.Flips) {
		if f.Status != FlipDone || slices.Contains(done, f) {
			out = append(out, x.flipView(f))
		}
	}
	return out
}

// myFlips is uid's P&L over all their flips, and the last 30 that landed, newest first.
func (x *Exchange) myFlips(uid int64) (pnl int64, out []FlipView) {
	out = []FlipView{}
	for _, f := range slices.Backward(x.st.Flips) {
		if f.Status == FlipDone && (f.From == uid || f.To == uid) {
			pnl += f.pnl(uid)
			out = append(out, x.flipView(f))
		}
	}
	slices.SortStableFunc(out, func(a, b FlipView) int { return b.Lands.Compare(*a.Lands) })
	return pnl, out[:min(len(out), 30)]
}
