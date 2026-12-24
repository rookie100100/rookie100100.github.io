package engine

import (
	"testing"
	"time"
)

func TestFlip(t *testing.T) {
	x, now, _, admin, a, b := setup(t)
	for _, d := range []int64{0, -5, MaxFlip + 1} {
		if _, err := x.RequestFlip(a, d, Heads); err == nil {
			t.Fatalf("$%d stake should be refused", d)
		}
	}
	if _, err := x.RequestFlip(admin, 5, Heads); err == nil {
		t.Fatal("admins can't flip")
	}
	f, err := x.RequestFlip(a, MaxFlip, Heads)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := x.RequestFlip(a, 5, Heads); err == nil {
		t.Fatal("one open request each")
	}
	if x.TakeFlip(a, f.ID) == nil {
		t.Fatal("can't take your own")
	}
	if err := x.TakeFlip(b, f.ID); err != nil {
		t.Fatal(err)
	}
	if x.TakeFlip(b, f.ID) == nil || x.CancelFlip(a, f.ID) == nil {
		t.Fatal("a taken flip can't be taken again or cancelled")
	}
	x.Tick()
	if f.Status != FlipFlipping || f.Result != "" || x.MeView(a).PnL != 0 {
		t.Fatalf("no result while in the air: %+v", f)
	}
	*now = now.Add(FlipTime + time.Millisecond)
	x.Tick()
	pa, pb := x.MeView(a).PnL, x.MeView(b).PnL
	if want := float64(MaxFlip * 100); pa != -pb || (pa == want) != (f.Result == Heads) || max(pa, pb) != want {
		t.Fatalf("result %s: %v %v", f.Result, pa, pb)
	}
	for _, r := range x.Leaderboard() {
		if r.Equal != 0 || r.PnL != map[int64]float64{a: pa, b: pb}[r.ID] {
			t.Fatalf("flips count in P&L but not equal-weighted: %+v", r)
		}
	}
	// Both sides come up.
	seen := map[string]bool{}
	for range 60 {
		g, err := x.RequestFlip(a, 1, Tails)
		if err != nil {
			t.Fatal(err)
		}
		x.TakeFlip(b, g.ID)
		*now = now.Add(FlipTime)
		x.Tick()
		seen[g.Result] = true
	}
	if len(seen) != 2 {
		t.Fatalf("only saw %v", seen)
	}
	g, _ := x.RequestFlip(a, 1, Tails)
	if err := x.CancelFlip(a, g.ID); err != nil || x.flip(g.ID) != nil {
		t.Fatal("cancel should drop it")
	}
	if n := len(x.FlipFeed()); n != flipFeed {
		t.Fatalf("feed has %d", n)
	}
}
