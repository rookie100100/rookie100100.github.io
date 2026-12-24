package engine

import (
	"encoding/json"
	"errors"
	"regexp"
	"slices"
)

// Masking hides a finished market's numbers (prices, result, cash and P&L)
// from everyone, on the site and in the API: they are sent as the string "***".
// Sizes, names and times still show, totals across markets stay right, and the
// admin's CSV exports keep the real values.

const maskText = `"***"`

// maskJSON encodes v, a struct, with the given keys (where present) as "***".
func maskJSON(v any, keys ...string) ([]byte, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var o map[string]json.RawMessage
	if err := json.Unmarshal(b, &o); err != nil {
		return nil, err
	}
	for _, k := range keys {
		if _, ok := o[k]; ok {
			o[k] = json.RawMessage(maskText)
		}
	}
	return json.Marshal(o)
}

func (s MarketSummary) MarshalJSON() ([]byte, error) {
	type raw MarketSummary
	if !s.Masked {
		return json.Marshal(raw(s))
	}
	return maskJSON(raw(s), "settle", "bid", "ask", "last", "indPrice")
}

func (r ResolutionView) MarshalJSON() ([]byte, error) {
	type raw ResolutionView
	if !r.Masked {
		return json.Marshal(raw(r))
	}
	return maskJSON(raw(r), "value")
}

func (t TradeView) MarshalJSON() ([]byte, error) {
	type raw TradeView
	if !t.Masked {
		return json.Marshal(raw(t))
	}
	return maskJSON(raw(t), "price")
}

func (h Holder) MarshalJSON() ([]byte, error) {
	type raw Holder
	if !h.Masked {
		return json.Marshal(raw(h))
	}
	return maskJSON(raw(h), "cash")
}

func (p PositionView) MarshalJSON() ([]byte, error) {
	type raw PositionView
	if !p.Masked {
		return json.Marshal(raw(p))
	}
	return maskJSON(raw(p), "avg", "cash", "pnl")
}

func (t TraderTrade) MarshalJSON() ([]byte, error) {
	type raw TraderTrade
	if !t.Masked {
		return json.Marshal(raw(t))
	}
	return maskJSON(raw(t), "price")
}

func (b Book) MarshalJSON() ([]byte, error) {
	type raw Book
	if !b.Masked {
		return json.Marshal(raw(b))
	}
	return maskJSON(raw(b), "last")
}

func (f Fill) MarshalJSON() ([]byte, error) {
	type raw Fill
	if !f.Masked {
		return json.Marshal(raw(f))
	}
	return maskJSON(raw(f), "price")
}

func (x *Exchange) masked(mid int64) bool {
	m := x.markets[mid]
	return m != nil && m.Masked
}

// amounts matches money-like numbers ("12 M", "$3.5M+", "-40k", "$90"), not
// plain counts, dates or years.
var amounts = regexp.MustCompile(`[-+]?\$?\d[\d.,]*\s?[kKmMbB]\b\+?|[-+]?\$\d[\d.,]*`)

func (n *News) shown() string {
	if n.Masked {
		return amounts.ReplaceAllString(n.Text, "$$***") // $$ is a literal $
	}
	return n.Text
}

// shownNotice is a notice as its trader sees it: a news pop-up follows its item.
func (x *Exchange) shownNotice(n *Notice) *Notice {
	if n.News {
		for _, w := range x.st.News {
			if w.ID == n.ID && w.Masked {
				c := *n
				c.Text = w.shown()
				return &c
			}
		}
	}
	return n
}

// MaskNews hides (or shows again) the amounts in a news item.
func (x *Exchange) MaskNews(id int64, on bool) error {
	i := slices.IndexFunc(x.st.News, func(n *News) bool { return n.ID == id })
	if i < 0 {
		return errors.New("Unknown news item.")
	}
	x.st.News[i].Masked = on
	x.dirty.News, x.dirty.Save = true, true
	for _, u := range x.st.Users {
		if slices.ContainsFunc(u.Notices, func(n *Notice) bool { return n.News && n.ID == id && !n.Seen }) {
			x.touchUser(u.ID)
		}
	}
	return nil
}
