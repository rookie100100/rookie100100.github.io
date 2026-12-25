// Package server serves the web app: JSON commands over POST, live updates
// over Server-Sent Events, and state saved to DATA_DIR/state.json.
package server

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"
	_ "time/tzdata" // Australia/Sydney on machines without a zone database

	"qtrading/internal/engine"
)

const (
	cookieName   = "qt_tok"
	stateFile    = "state.json"
	tickEvery    = 250 * time.Millisecond
	lbEvery      = 2 * time.Second
	saveEvery    = time.Second     // state.json is rewritten at most this often
	botListEvery = 2 * time.Second // market list to bot streams at most this often
)

type Config struct {
	DataDir       string
	AdminPassword string
	Public        fs.FS
	AllowOrigins  []string // other origins allowed to call the API (CORS)
}

type Server struct {
	cfg Config
	mu  sync.Mutex // guards x
	x   *engine.Exchange

	cmu     sync.Mutex
	clients map[*client]bool

	lmu     sync.Mutex
	buckets map[int64]*bucket

	stop chan struct{}
	done chan struct{}

	build string  // hash of the web files; pages reload when it changes
	push  *pusher // nil if the VAPID key couldn't be set up

	visits *visitLog
}

type client struct {
	uid     int64
	admin   bool
	browser string // random visitor ID, see visits.go
	bot     bool   // light stream: books, trades, fills; no chart, chat or leaderboard
	ch      chan []byte
	gone    chan struct{}
	once    sync.Once
}

func (c *client) push(b []byte) {
	select {
	case c.ch <- b:
	default: // too slow: drop it; the browser reconnects and gets a snapshot
		c.once.Do(func() { close(c.gone) })
	}
}

func New(cfg Config) (*Server, error) {
	if err := os.MkdirAll(cfg.DataDir, 0o755); err != nil {
		return nil, err
	}
	var st *engine.State
	b, err := os.ReadFile(filepath.Join(cfg.DataDir, stateFile))
	switch {
	case err == nil:
		st = &engine.State{}
		if err := json.Unmarshal(b, st); err != nil {
			return nil, fmt.Errorf("%s is corrupt: %w", stateFile, err)
		}
	case !errors.Is(err, os.ErrNotExist):
		return nil, err
	}
	x := engine.New(st, nil)
	s := &Server{cfg: cfg, x: x, clients: map[*client]bool{}, buckets: map[int64]*bucket{},
		stop: make(chan struct{}), done: make(chan struct{}), build: buildID(cfg.Public)}
	if s.push, err = newPusher(cfg.DataDir); err != nil {
		log.Printf("web push off: %v", err)
	}
	s.visits = newVisitLog(cfg.DataDir, time.Now())
	go s.visits.loop(s.stop)
	go s.loop()
	return s, nil
}

// buildID fingerprints the web files, so open pages can tell when a restart
// shipped a new version and reload themselves.
func buildID(pub fs.FS) string {
	h := sha256.New()
	if pub != nil {
		for _, f := range []string{"index.html", "app.js", "style.css", "mobile.css", "theme-pm.css"} {
			b, _ := fs.ReadFile(pub, f)
			h.Write(b)
		}
	}
	return hex.EncodeToString(h.Sum(nil))[:12]
}

// Close stops the loop and saves state.
func (s *Server) Close() {
	close(s.stop)
	<-s.done
	<-s.visits.done
	s.mu.Lock()
	b, err := json.MarshalIndent(s.x.State(), "", " ")
	s.mu.Unlock()
	if err == nil {
		s.write(b)
	}
}

func (s *Server) write(b []byte) {
	p := filepath.Join(s.cfg.DataDir, stateFile)
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		log.Printf("save: %v", err)
		return
	}
	if err := os.Rename(tmp, p); err != nil {
		log.Printf("save: %v", err)
	}
}

func event(name string, v any) []byte {
	b, _ := json.Marshal(v)
	var buf bytes.Buffer
	buf.WriteString("event: " + name + "\ndata: ")
	buf.Write(b)
	buf.WriteString("\n\n")
	return buf.Bytes()
}

type marketsMsg struct {
	Series  []engine.SeriesView    `json:"series"`
	Markets []engine.MarketSummary `json:"markets"`
}

// loop runs timers (order expiry, auction ends), pushes changes and saves.
func (s *Server) loop() {
	defer close(s.done)
	t := time.NewTicker(tickEvery)
	defer t.Stop()
	tk := &ticker{lbDirty: true}
	for {
		select {
		case <-s.stop:
			return
		case <-t.C:
		}
		s.step(tk)
	}
}

// ticker is what carries over between ticks: throttled sends and saves.
type ticker struct {
	lastLB, lastSave, lastBotList    time.Time
	lbDirty, saveDirty, botListDirty bool
}

// step runs one tick. A panic here used to kill the whole server; now it is
// logged with its stack and the next tick carries on.
func (s *Server) step(tk *ticker) {
	locked := false
	defer func() {
		if r := recover(); r != nil {
			if locked {
				s.mu.Unlock()
			}
			log.Printf("PANIC in tick: %v\n%s", r, debug.Stack())
		}
	}()
	{
		clients := s.clientList()
		s.mu.Lock()
		locked = true
		s.x.Tick()
		d := s.x.Drain()
		web, bots := false, false
		for _, c := range clients {
			web, bots = web || !c.bot, bots || c.bot
		}
		var pub, adm, botList []byte
		if d.List && web {
			pub = event("markets", marketsMsg{s.x.SeriesList(), s.x.Summaries(false)})
			adm = event("markets", marketsMsg{s.x.SeriesList(), s.x.Summaries(true)})
		}
		tk.botListDirty = tk.botListDirty || d.List
		if bots && tk.botListDirty && time.Since(tk.lastBotList) >= botListEvery {
			botList = event("markets", marketsMsg{s.x.SeriesList(), s.x.Summaries(false)})
			tk.botListDirty, tk.lastBotList = false, time.Now()
		}
		var details, books [][]byte
		for mid := range d.Markets {
			if m := s.x.Market(mid); m != nil {
				if web {
					details = append(details, event("detail", s.x.Detail(m)))
				}
				if bots && m.Status != engine.Rejected {
					books = append(books, event("book", s.x.Book(m)))
				}
			}
		}
		var trades []byte
		if bots && len(d.Trades) > 0 {
			ts := make([]engine.PublicTrade, len(d.Trades))
			for i, t := range d.Trades {
				ts[i] = engine.PublicTradeOf(t)
			}
			trades = event("trades", ts)
		}
		fills := map[int64][]engine.Fill{}
		for _, f := range d.Fills {
			fills[f.UserID()] = append(fills[f.UserID()], f)
		}
		fillEv := map[int64][]byte{}
		for uid, fs := range fills {
			fillEv[uid] = event("fills", fs)
		}
		var chat []byte
		if d.Chat {
			chat = event("chat", s.x.ChatFeed())
		}
		var news []byte
		if d.News {
			news = event("news", s.x.NewsFeed())
		}
		var flips []byte
		if d.Flips {
			flips = event("flips", s.x.FlipFeed())
		}
		mes, botMes := map[int64][]byte{}, map[int64][]byte{}
		for _, c := range clients {
			if c.uid == 0 || !d.Users[c.uid] {
				continue
			}
			if c.bot && botMes[c.uid] == nil {
				botMes[c.uid] = event("me", s.x.BotMe(c.uid))
			} else if !c.bot && mes[c.uid] == nil {
				mes[c.uid] = event("me", s.x.MeView(c.uid))
			}
		}
		tk.lbDirty = tk.lbDirty || len(d.Markets) > 0 || len(d.Users) > 0 // users: new sign-ups join the board
		var lb []byte
		if web && tk.lbDirty && time.Since(tk.lastLB) >= lbEvery {
			lb = event("leaderboard", s.x.Leaderboard())
			tk.lbDirty, tk.lastLB = false, time.Now()
		}
		subs := map[int64][]engine.PushSub{}
		for _, n := range d.Notes {
			if subs[n.UserID] == nil {
				subs[n.UserID] = s.x.PushSubs(n.UserID)
			}
		}
		var save []byte
		tk.saveDirty = tk.saveDirty || d.Save
		if tk.saveDirty && time.Since(tk.lastSave) >= saveEvery {
			save, _ = json.MarshalIndent(s.x.State(), "", " ")
			tk.saveDirty, tk.lastSave = false, time.Now()
		}
		locked = false
		s.mu.Unlock()

		s.notify(d.Notes, subs)
		if save != nil {
			s.write(save)
		}
		for _, c := range clients {
			if c.bot {
				if botList != nil {
					c.push(botList)
				}
				for _, b := range books {
					c.push(b)
				}
				if trades != nil {
					c.push(trades)
				}
				if b := botMes[c.uid]; b != nil {
					c.push(b)
				}
				if b := fillEv[c.uid]; b != nil {
					c.push(b)
				}
				continue
			}
			if c.admin && adm != nil {
				c.push(adm)
			} else if pub != nil {
				c.push(pub)
			}
			for _, b := range details {
				c.push(b)
			}
			if chat != nil {
				c.push(chat)
			}
			if news != nil {
				c.push(news)
			}
			if flips != nil { // before "me", so the page can hold back the P&L until the coin lands
				c.push(flips)
			}
			if b := mes[c.uid]; b != nil {
				c.push(b)
			}
			if b := fillEv[c.uid]; b != nil {
				c.push(b)
			}
			if lb != nil {
				c.push(lb)
			}
		}
	}
}

func (s *Server) clientList() []*client {
	s.cmu.Lock()
	defer s.cmu.Unlock()
	out := make([]*client, 0, len(s.clients))
	for c := range s.clients {
		out = append(out, c)
	}
	return out
}

// ---------------------------------------------------------------- http

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/stream", s.stream)
	mux.HandleFunc("POST /api/login", s.login)
	mux.HandleFunc("POST /api/logout", s.logout)
	mux.HandleFunc("POST /api/cmd", s.cmd)
	mux.HandleFunc("POST /api/view", s.view)
	mux.HandleFunc("GET /api/admin/views", s.views)
	mux.HandleFunc("GET /api/admin/trades.csv", s.csv("trades", func() [][]string { return s.x.TradesCSV() }))
	mux.HandleFunc("GET /api/admin/positions.csv", s.csv("positions", func() [][]string { return s.x.PositionsCSV() }))
	mux.HandleFunc("GET /api/trader/{id}", s.trader)
	mux.HandleFunc("GET /api/fills", s.fills)
	mux.HandleFunc("GET /api/push/key", func(w http.ResponseWriter, r *http.Request) {
		if s.push == nil {
			reply(w, nil, errors.New("Notifications are off on this server."))
			return
		}
		reply(w, s.push.pub, nil)
	})
	files := http.FileServerFS(s.cfg.Public)
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		files.ServeHTTP(w, r)
	})
	return cors(s.cfg.AllowOrigins, mux)
}

func hashToken(t string) string {
	h := sha256.Sum256([]byte(t))
	return hex.EncodeToString(h[:])
}

// token reads the login token: the Authorization header (fetch from another
// origin, e.g. GitHub Pages), then ?t= (EventSource and download links can't
// send headers), then the cookie (pages served by this server).
func token(r *http.Request) string {
	if t, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok && t != "" {
		return t
	}
	if t := r.URL.Query().Get("t"); t != "" {
		return t
	}
	if c, err := r.Cookie(cookieName); err == nil {
		return c.Value
	}
	return ""
}

// user returns the logged-in user (nil if none). Call with s.mu held.
func (s *Server) user(r *http.Request) *engine.User {
	t := token(r)
	if t == "" {
		return nil
	}
	return s.x.UserByToken(hashToken(t))
}

// cors lets the listed origins (the GitHub Pages frontend) call the API. Auth
// is a bearer token, not a cookie, so credentials are not allowed.
func cors(origins []string, next http.Handler) http.Handler {
	ok := map[string]bool{}
	for _, o := range origins {
		if o = strings.TrimRight(strings.TrimSpace(o), "/"); o != "" {
			ok[o] = true
		}
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if o := r.Header.Get("Origin"); ok[o] {
			h := w.Header()
			h.Set("Access-Control-Allow-Origin", o)
			h.Add("Vary", "Origin")
			if r.Method == http.MethodOptions {
				h.Set("Access-Control-Allow-Methods", "GET, POST")
				h.Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
				h.Set("Access-Control-Max-Age", "600")
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func reply(w http.ResponseWriter, data any, err error) {
	w.Header().Set("Content-Type", "application/json")
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
		return
	}
	json.NewEncoder(w).Encode(map[string]any{"ok": true, "data": data})
}

// readJSON insists on a JSON body, which also keeps other sites from posting forms here.
func readJSON(r *http.Request, v any) error {
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		return errors.New("Expected JSON.")
	}
	if err := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 16<<10)).Decode(v); err != nil {
		return errors.New("Bad request.")
	}
	return nil
}

func (s *Server) stream(w http.ResponseWriter, r *http.Request) {
	fl, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", 500)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no")

	c := &client{ch: make(chan []byte, 256), gone: make(chan struct{}), bot: r.URL.Query().Get("bot") == "1"}
	if v := r.URL.Query().Get("v"); visitorID.MatchString(v) {
		c.browser = v
	}
	s.mu.Lock()
	u := s.user(r)
	if u != nil {
		c.uid, c.admin = u.ID, u.Admin
	}
	var snap []byte
	if c.bot {
		var me *engine.BotMe
		if u != nil {
			me = s.x.BotMe(u.ID)
		}
		books := []engine.Book{}
		for _, m := range s.x.State().Markets {
			if m.Status != engine.Rejected {
				books = append(books, s.x.Book(m))
			}
		}
		snap = event("snapshot", map[string]any{
			"serverTime": time.Now().UnixMilli(),
			"seq":        s.x.State().NextID,
			"me":         me,
			"series":     s.x.SeriesList(),
			"markets":    s.x.Summaries(false),
			"books":      books,
		})
	} else {
		var me *engine.Me
		if u != nil {
			me = s.x.MeView(u.ID)
		}
		details := []engine.MarketDetail{}
		for _, m := range s.x.State().Markets {
			if m.Status != engine.Rejected {
				details = append(details, s.x.Detail(m))
			}
		}
		snap = event("snapshot", map[string]any{
			"serverTime":  time.Now().UnixMilli(),
			"me":          me,
			"series":      s.x.SeriesList(),
			"markets":     s.x.Summaries(c.admin),
			"details":     details,
			"chat":        s.x.ChatFeed(),
			"news":        s.x.NewsFeed(),
			"flips":       s.x.FlipFeed(),
			"leaderboard": s.x.Leaderboard(),
			"adminLogin":  s.cfg.AdminPassword != "",
			"build":       s.build,
		})
	}
	s.mu.Unlock()

	s.cmu.Lock()
	s.clients[c] = true
	s.cmu.Unlock()
	defer func() {
		s.cmu.Lock()
		delete(s.clients, c)
		s.cmu.Unlock()
	}()

	w.Write([]byte("retry: 500\n\n")) // reconnect fast after a restart
	w.Write(snap)
	fl.Flush()
	ka := time.NewTicker(20 * time.Second)
	defer ka.Stop()
	for {
		select {
		case b := <-c.ch:
			if _, err := w.Write(b); err != nil {
				return
			}
			// Write whatever else is queued before flushing.
			for n := len(c.ch); n > 0; n-- {
				w.Write(<-c.ch)
			}
			fl.Flush()
		case <-ka.C:
			w.Write([]byte(": ping\n\n"))
			fl.Flush()
		case <-c.gone:
			return
		case <-r.Context().Done():
			return
		case <-s.stop:
			return
		}
	}
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	var req struct{ Name, Password, Pin string }
	if err := readJSON(r, &req); err != nil {
		reply(w, nil, err)
		return
	}
	if engine.IsAdminName(req.Name) {
		if s.cfg.AdminPassword == "" {
			reply(w, nil, errors.New("Admin login is off (start the server with ADMIN_PASSWORD set)."))
			return
		}
		a, b := sha256.Sum256([]byte(req.Password)), sha256.Sum256([]byte(s.cfg.AdminPassword))
		if subtle.ConstantTimeCompare(a[:], b[:]) != 1 {
			time.Sleep(500 * time.Millisecond)
			reply(w, nil, errors.New("Wrong admin password."))
			return
		}
	}
	raw := make([]byte, 32)
	rand.Read(raw)
	tok := hex.EncodeToString(raw)
	s.mu.Lock()
	u, created, err := s.x.Login(req.Name, req.Pin, hashToken(tok))
	s.mu.Unlock()
	if err != nil {
		time.Sleep(300 * time.Millisecond)
		reply(w, nil, err)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: tok, Path: "/", HttpOnly: true,
		SameSite: http.SameSiteLaxMode, MaxAge: 365 * 24 * 3600, Secure: r.TLS != nil})
	reply(w, map[string]any{"name": u.Name, "token": tok, "created": created}, nil)
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if t := token(r); t != "" {
		s.mu.Lock()
		s.x.Logout(hashToken(t))
		s.mu.Unlock()
	}
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: "", Path: "/", MaxAge: -1})
	reply(w, nil, nil)
}

type command struct {
	Op string `json:"op"`
	engine.OrderReq
	OrderID     int64             `json:"orderId"`
	Theo        int64             `json:"theo"`
	Spread      int64             `json:"spread"`
	Level       *int64            `json:"level"` // cancelAll: only orders at this price
	Spec        engine.MarketSpec `json:"spec"`
	Action      string            `json:"action"`
	Value       int64             `json:"value"`
	Ends        *time.Time        `json:"ends"`
	SeriesID    int64             `json:"seriesId"`
	Name        string            `json:"name"`
	Question    string            `json:"question"`
	Description string            `json:"description"`
	Tick        int64             `json:"tick"`
	Mult        int64             `json:"mult"` // optional: the multiplier the caller's prices assume
	Affirm      bool              `json:"affirm"`
	Text        string            `json:"text"`
	ChatID      int64             `json:"chatId"`
	Emoji       string            `json:"emoji"`
	Word        string            `json:"word"`
	RFQ         engine.RFQReq     `json:"rfq"`
	RFQID       int64             `json:"rfqId"`
	Bid         int64             `json:"bid"`
	Ask         int64             `json:"ask"`
	Sub         engine.PushSub    `json:"sub"`
	FlipID      int64             `json:"flipId"`
	Call        string            `json:"call"`     // flip: HEADS or TAILS
	Opponent    int64             `json:"opponent"` // flip: who to ask (0: anyone)
}

func (s *Server) cmd(w http.ResponseWriter, r *http.Request) {
	var c command
	if err := readJSON(r, &c); err != nil {
		reply(w, nil, err)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	u := s.user(r)
	if u == nil {
		reply(w, nil, errors.New("Log in first."))
		return
	}
	if !s.allow(u.ID) {
		reply(w, nil, errors.New("Slow down a little."))
		return
	}
	x := s.x
	adminOnly := strings.HasPrefix(c.Op, "series.") || strings.HasPrefix(c.Op, "market.") || strings.HasPrefix(c.Op, "admin.")
	if adminOnly && !u.Admin {
		reply(w, nil, errors.New("Admins only."))
		return
	}
	switch c.Op {
	case "order", "quote", "cancelAll", "resolve", "settle", "mult", "rfq", "rfq.quote", "rfq.trade", "market.action", "market.edit":
		mid := c.MarketID
		if c.Op == "rfq" {
			mid = c.RFQ.MarketID
		}
		if err := x.CheckMult(mid, c.Mult); err != nil {
			reply(w, nil, err)
			return
		}
	}
	var data any
	var err error
	switch c.Op {
	case "mult":
		err = x.SetMult(u.ID, c.MarketID, c.Value)
	case "order":
		data, err = x.PlaceOrder(u.ID, c.OrderReq)
	case "quote":
		data, err = x.Quote(u.ID, engine.QuoteReq{MarketID: c.MarketID, Theo: c.Theo, Spread: c.Spread, Qty: c.Qty, Expires: c.Expires})
	case "replace":
		data, err = x.Replace(u.ID, c.OrderID, c.Price, c.Qty, c.Expires, c.ClientID)
	case "cancel":
		err = x.Cancel(u.ID, c.OrderID)
	case "cancelAll":
		data = x.CancelAll(u.ID, c.MarketID, c.Side, c.Level)
	case "propose":
		var m *engine.Market
		if m, err = x.Propose(u.ID, c.Spec); err == nil {
			data = m.ID
		}
	case "proposeWord":
		var m *engine.Market
		if m, err = x.ProposeWord(u.ID, c.SeriesID, c.Word); err == nil {
			data = m.ID
		}
	case "resolve":
		err = x.ProposeResolution(u.ID, c.MarketID, c.Value)
	case "settle":
		err = x.SettleAlone(u.ID, c.MarketID, c.Value)
	case "chat":
		err = x.Say(u.ID, c.MarketID, c.Text)
	case "react":
		err = x.ReactTo(u.ID, c.ChatID, c.Emoji)
	case "count":
		err = x.Bump(u.ID, c.MarketID, c.Value)
	case "rfq":
		var q *engine.RFQ
		if q, err = x.RequestQuote(u.ID, c.RFQ); err == nil {
			data = q.ID
		}
	case "admin.notice":
		err = x.SendNotice(c.Name, c.Text)
	case "admin.newsMask": // affirm: hide the amounts, else show them again
		err = x.MaskNews(c.Value, c.Affirm)
	case "news":
		err = x.PostNews(u.ID, c.Text, c.MarketID)
	case "news.del":
		err = x.DeleteNews(u.ID, c.Value)
	case "notice.ack":
		x.AckNotice(u.ID, c.Value)
	case "push.sub":
		err = x.SetPush(u.ID, c.Sub)
	case "rfq.quote":
		err = x.AnswerRFQ(u.ID, c.RFQID, c.Bid, c.Ask, false)
	case "rfq.pass":
		err = x.AnswerRFQ(u.ID, c.RFQID, 0, 0, true)
	case "rfq.trade":
		err = x.TradeRFQ(u.ID, c.RFQID, c.Side)
	case "rfq.cancel":
		err = x.CancelRFQ(u.ID, c.RFQID)
	case "flip": // value: dollars a side
		var f *engine.Flip
		if f, err = x.RequestFlip(u.ID, c.Value, c.Call, c.Opponent); err == nil {
			data = f.ID
		}
	case "flip.take":
		err = x.TakeFlip(u.ID, c.FlipID)
	case "flip.seen":
		x.SeenFlip(u.ID, c.FlipID)
	case "flip.decline":
		err = x.DeclineFlip(u.ID, c.FlipID)
	case "flip.cancel":
		err = x.CancelFlip(u.ID, c.FlipID)
	case "anon":
		err = x.SetAnon(u.ID, c.Affirm)
	case "vote":
		err = x.VoteResolution(u.ID, c.MarketID, c.Affirm)
	case "series.create":
		var sr *engine.Series
		if sr, err = x.CreateSeries(c.Name); err == nil {
			data = sr.ID
		}
	case "series.rename":
		err = x.RenameSeries(c.SeriesID, c.Name)
	case "series.move":
		err = x.MoveSeries(c.SeriesID, c.Value)
	case "series.delete":
		err = x.DeleteSeries(c.SeriesID)
	case "series.action":
		data, err = x.SeriesAction(c.SeriesID, c.Action, c.Ends)
	case "market.action":
		err = x.Action(c.MarketID, c.Action, c.Value, c.Ends)
	case "market.edit":
		err = x.Edit(c.MarketID, c.Question, c.Description, c.SeriesID, c.Tick)
	default:
		err = errors.New("Unknown command.")
	}
	reply(w, data, err)
}

// trader serves one trader's public portfolio: positions and every fill.
func (s *Server) trader(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	s.mu.Lock()
	u := s.user(r)
	v := s.x.Trader(id, u != nil && u.Admin, u != nil && u.ID == id)
	s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if v == nil {
		w.WriteHeader(http.StatusNotFound)
		json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "No such trader."})
		return
	}
	json.NewEncoder(w).Encode(map[string]any{"ok": true, "data": v})
}

// fills is the caller's order-book fills after ?since=<seq>, for catching up
// after a reconnect. At most 1000; call again from the last seq for more.
func (s *Server) fills(w http.ResponseWriter, r *http.Request) {
	since, _ := strconv.ParseInt(r.URL.Query().Get("since"), 10, 64)
	s.mu.Lock()
	u := s.user(r)
	var fs []engine.Fill
	if u != nil {
		fs = s.x.FillsSince(u.ID, since)
	}
	s.mu.Unlock()
	if u == nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "Log in first."})
		return
	}
	reply(w, fs, nil)
}

func (s *Server) csv(name string, rows func() [][]string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		u := s.user(r)
		var data [][]string
		if u != nil && u.Admin {
			data = rows()
		}
		s.mu.Unlock()
		if data == nil {
			http.Error(w, "admins only", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "text/csv")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s-%s.csv"`, name, time.Now().Format("2006-01-02-1504")))
		csv.NewWriter(w).WriteAll(data)
	}
}

// ---------------------------------------------------------------- rate limit

type bucket struct {
	tokens float64
	last   time.Time
}

// allow is a token bucket per user: bursts of 30, refilling 15 a second.
func (s *Server) allow(uid int64) bool {
	s.lmu.Lock()
	defer s.lmu.Unlock()
	now := time.Now()
	b := s.buckets[uid]
	if b == nil {
		b = &bucket{tokens: 30, last: now}
		s.buckets[uid] = b
	}
	b.tokens = min(30, b.tokens+now.Sub(b.last).Seconds()*15)
	b.last = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}
