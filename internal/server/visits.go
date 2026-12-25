package server

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"sync"
	"time"
)

// Visit logging, for the admin's Viewers page. A page that is on screen says so
// every 25 seconds; sightings of one browser less than visitGap apart are one
// visit. Kept in visits.json, apart from the exchange's state. No IP addresses
// or browser details are stored: a browser is a random ID it made up itself.
// Logged-in admins aren't counted.
const (
	visitsFile   = "visits.json"
	visitGap     = 5 * time.Minute  // away longer than this starts a new visit
	viewingFor   = 60 * time.Second // seen this recently = looking now
	visitsSave   = 30 * time.Second
	visitsKeep   = 400 * 24 * time.Hour
	visitsPerMin = 120 // new visits, over all browsers: the endpoint needs no login
)

var visitorID = regexp.MustCompile(`^[0-9a-f]{16}$`)

// Visit is one stretch of someone having the page on screen. Times are Unix seconds.
type Visit struct {
	Browser string `json:"b"`
	User    int64  `json:"u,omitempty"` // 0: not logged in
	Start   int64  `json:"s"`
	End     int64  `json:"e"` // last seen
}

type visitLog struct {
	mu     sync.Mutex
	path   string
	all    []*Visit          // by start
	last   map[string]*Visit // each browser's latest
	dirty  bool
	minute int64 // rate limit on new visits
	fresh  int
	done   chan struct{}
}

func newVisitLog(dir string, now time.Time) *visitLog {
	l := &visitLog{path: filepath.Join(dir, visitsFile), last: map[string]*Visit{}, done: make(chan struct{})}
	b, err := os.ReadFile(l.path)
	if err == nil {
		var vs []*Visit
		if err = json.Unmarshal(b, &vs); err != nil {
			os.Rename(l.path, l.path+".bad") // keep it, and start again
		}
		for _, v := range vs {
			if err == nil && v != nil && v.End >= now.Add(-visitsKeep).Unix() {
				l.all = append(l.all, v)
				l.last[v.Browser] = v
			}
		}
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Printf("visits: %v", err)
	}
	return l
}

// seen records that a browser has the page on screen.
func (l *visitLog) seen(browser string, uid int64, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	t := now.Unix()
	if v := l.last[browser]; v != nil && t-v.End <= int64(visitGap/time.Second) && (uid == 0 || v.User == 0 || v.User == uid) {
		v.End = max(v.End, t)
		if uid != 0 {
			v.User = uid
		}
		l.dirty = true
		return
	}
	if m := t / 60; m != l.minute {
		l.minute, l.fresh = m, 0
	}
	if l.fresh++; l.fresh > visitsPerMin {
		return
	}
	v := &Visit{Browser: browser, User: uid, Start: t, End: t}
	l.all = append(l.all, v)
	l.last[browser] = v
	l.dirty = true
}

func (l *visitLog) save() {
	l.mu.Lock()
	if !l.dirty {
		l.mu.Unlock()
		return
	}
	b, err := json.Marshal(l.all)
	l.dirty = false
	l.mu.Unlock()
	if err == nil {
		if err = os.WriteFile(l.path+".tmp", b, 0o600); err == nil {
			err = os.Rename(l.path+".tmp", l.path)
		}
	}
	if err != nil {
		log.Printf("save visits: %v", err)
		l.mu.Lock()
		l.dirty = true
		l.mu.Unlock()
	}
}

// loop saves now and then, and once more when stop closes. Restarts kill the
// server outright, which loses at most visitsSave; the pages report again
// within visitGap, so their visits carry on.
func (l *visitLog) loop(stop <-chan struct{}) {
	defer close(l.done)
	t := time.NewTicker(visitsSave)
	defer t.Stop()
	for {
		select {
		case <-stop:
			l.save()
			return
		case <-t.C:
			l.save()
		}
	}
}

type viewBar struct {
	At int64   `json:"at"` // start: Unix ms, or the hour of the day
	N  float64 `json:"n"`
}

type viewDay struct {
	At       int64 `json:"at"`
	Visitors int   `json:"visitors"`
	LoggedIn int   `json:"loggedIn"`
	Visits   int   `json:"visits"`
	Secs     int64 `json:"secs"` // total time on screen
}

type viewVisit struct {
	Start int64 `json:"start"`
	Secs  int64 `json:"secs"`
	Live  bool  `json:"live"`
	User  int64 `json:"user"`
	// Filled in by the handler.
	Name string `json:"name"`
	Anon bool   `json:"anon"`
}

type viewStats struct {
	Since      int64       `json:"since"` // first visit logged, Unix ms; 0 if none
	Now        int         `json:"now"`
	NowIn      int         `json:"nowIn"`      // of those, logged in
	Background int         `json:"background"` // connected but not on screen
	Day        []viewBar   `json:"day"`        // last 24 hours, by 15 minutes
	Week       []viewBar   `json:"week"`       // last 7 days, by 2 hours
	Hours      []viewBar   `json:"hours"`      // average viewers by hour of the day, last 30 days
	Days       []viewDay   `json:"days"`       // newest first, at most 30
	Recent     []viewVisit `json:"recent"`     // newest first
}

// stats sums up the log. connected is the browser of every open page.
func (l *visitLog) stats(now time.Time, loc *time.Location, connected []string) viewStats {
	l.mu.Lock()
	all := make([]Visit, len(l.all))
	for i, v := range l.all {
		all[i] = *v
	}
	l.mu.Unlock()

	// One person = one trader, over all their devices. A browser that has logged
	// in counts as its trader even when logged out.
	owner := map[string]int64{}
	for _, v := range all {
		if v.User != 0 {
			owner[v.Browser] = v.User
		}
	}
	uidOf := func(v Visit) int64 {
		if v.User != 0 {
			return v.User
		}
		return owner[v.Browser]
	}
	person := func(v Visit) string {
		if u := uidOf(v); u != 0 {
			return "u" + strconv.FormatInt(u, 10)
		}
		return v.Browser
	}
	t := now.Unix()
	live := func(v Visit) bool { return t-v.End <= int64(viewingFor/time.Second) }

	st := viewStats{Days: []viewDay{}, Recent: []viewVisit{}}
	looking, nowIn, lookingBr := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, v := range all {
		if st.Since == 0 || v.Start*1000 < st.Since {
			st.Since = v.Start * 1000
		}
		if live(v) {
			looking[person(v)], lookingBr[v.Browser] = true, true
			if v.User != 0 {
				nowIn[person(v)] = true
			}
		}
	}
	st.Now, st.NowIn = len(looking), len(nowIn)
	bg := map[string]bool{}
	for _, b := range connected {
		if b != "" && !lookingBr[b] {
			bg[b] = true
		}
	}
	st.Background = len(bg)

	// series counts the different people seen in each of n buckets of width
	// secs, the last one holding now.
	series := func(n, secs int64) []viewBar {
		// Buckets line up with local time.
		_, off := now.Zone()
		first := (t+int64(off))/secs*secs - int64(off) - (n-1)*secs
		sets := make([]map[string]bool, n)
		for _, v := range all {
			if v.End < first {
				continue
			}
			for i := max(0, (v.Start-first)/secs); i <= min(n-1, (v.End-first)/secs); i++ {
				if sets[i] == nil {
					sets[i] = map[string]bool{}
				}
				sets[i][person(v)] = true
			}
		}
		out := make([]viewBar, n)
		for i := range out {
			out[i] = viewBar{(first + int64(i)*secs) * 1000, float64(len(sets[i]))}
		}
		return out
	}
	now = now.In(loc)
	st.Day, st.Week = series(96, 15*60), series(84, 2*3600)

	st.Hours = make([]viewBar, 24)
	var sum, n [24]float64
	for _, b := range series(30*24, 3600) {
		if st.Since != 0 && b.At+3600e3 > st.Since { // only hours since logging began
			h := time.UnixMilli(b.At).In(loc).Hour()
			sum[h] += b.N
			n[h]++
		}
	}
	for h := range st.Hours {
		st.Hours[h].At = int64(h)
		if n[h] > 0 {
			st.Hours[h].N = sum[h] / n[h]
		}
	}

	for i := 0; i < 30 && st.Since != 0; i++ {
		from := time.Date(now.Year(), now.Month(), now.Day()-i, 0, 0, 0, 0, loc)
		a, b := from.Unix(), from.AddDate(0, 0, 1).Unix()
		if b*1000 <= st.Since {
			break
		}
		d := viewDay{At: a * 1000}
		ppl, in := map[string]bool{}, map[string]bool{}
		for _, v := range all {
			if v.Start >= b || v.End < a {
				continue
			}
			d.Visits++
			d.Secs += min(v.End, b) - max(v.Start, a)
			ppl[person(v)] = true
			if uidOf(v) != 0 {
				in[person(v)] = true
			}
		}
		d.Visitors, d.LoggedIn = len(ppl), len(in)
		st.Days = append(st.Days, d)
	}
	for i := len(all) - 1; i >= 0 && len(st.Recent) < 100; i-- {
		v := all[i]
		st.Recent = append(st.Recent, viewVisit{Start: v.Start * 1000, Secs: v.End - v.Start, Live: live(v), User: v.User})
	}
	return st
}

// view is a page saying it is on screen.
func (s *Server) view(w http.ResponseWriter, r *http.Request) {
	var req struct {
		V string `json:"v"`
	}
	if err := readJSON(r, &req); err != nil {
		reply(w, nil, err)
		return
	}
	if !visitorID.MatchString(req.V) {
		reply(w, nil, errors.New("Bad request."))
		return
	}
	var uid int64
	var admin bool
	s.mu.Lock()
	if u := s.user(r); u != nil {
		uid, admin = u.ID, u.Admin
	}
	s.mu.Unlock()
	if !admin {
		s.visits.seen(req.V, uid, time.Now())
	}
	reply(w, nil, nil)
}

// views is the admin's Viewers page. Like the CSV exports, it shows real names.
func (s *Server) views(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	u := s.user(r)
	ok := u != nil && u.Admin
	s.mu.Unlock()
	if !ok {
		reply(w, nil, errors.New("Admins only."))
		return
	}
	var connected []string
	for _, c := range s.clientList() {
		if !c.bot && !c.admin {
			connected = append(connected, c.browser)
		}
	}
	loc, err := time.LoadLocation("Australia/Sydney")
	if err != nil {
		loc = time.Local
	}
	st := s.visits.stats(time.Now().In(loc), loc, connected)
	s.mu.Lock()
	for i := range st.Recent {
		if u := s.x.User(st.Recent[i].User); u != nil {
			st.Recent[i].Name, st.Recent[i].Anon = u.Name, u.Alias != ""
		}
	}
	s.mu.Unlock()
	reply(w, st, nil)
}
