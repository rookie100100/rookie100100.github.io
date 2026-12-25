package server

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestVisits(t *testing.T) {
	loc, err := time.LoadLocation("Australia/Sydney")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	at := func(day, h, m int) time.Time { return time.Date(2026, 12, day, h, m, 0, 0, loc) }
	l := newVisitLog(dir, at(24, 0, 0))
	l.seen("a", 0, at(24, 10, 0))
	l.seen("a", 7, at(24, 10, 4)) // logged in mid-visit: same visit
	l.seen("a", 0, at(24, 10, 30))
	l.seen("phone", 7, at(24, 10, 30)) // same trader, other device
	l.seen("b", 0, at(24, 23, 58))
	l.save()
	l = newVisitLog(dir, at(25, 0, 1)) // a restart carries the visit on
	l.seen("b", 0, at(25, 0, 2))

	st := l.stats(at(25, 0, 2), loc, []string{"b", "c", "c", ""})
	if st.Now != 1 || st.NowIn != 0 || st.Background != 1 {
		t.Fatalf("now %d, in %d, background %d", st.Now, st.NowIn, st.Background)
	}
	if len(st.Recent) != 4 || !st.Recent[0].Live || st.Recent[0].Secs != 240 || st.Recent[3].User != 7 {
		t.Fatalf("recent %+v", st.Recent)
	}
	want := []viewDay{
		{At: at(25, 0, 0).UnixMilli(), Visitors: 1, Visits: 1, Secs: 120},
		{At: at(24, 0, 0).UnixMilli(), Visitors: 2, LoggedIn: 1, Visits: 4, Secs: 360},
	}
	if len(st.Days) != 2 || st.Days[0] != want[0] || st.Days[1] != want[1] {
		t.Fatalf("days %+v", st.Days)
	}
	if last := st.Day[95]; last.At != at(25, 0, 0).UnixMilli() || last.N != 1 {
		t.Fatalf("last bucket %+v", last)
	}
	if st.Hours[10].N != 1 || st.Hours[11].N != 0 || st.Hours[23].N != 1 {
		t.Fatalf("hours %+v", st.Hours)
	}
}

func TestViewEndpoints(t *testing.T) {
	s, err := New(Config{DataDir: t.TempDir(), AdminPassword: "testpw"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	h := s.Handler()
	call := func(method, path, tok, body string) (code int, data map[string]any) {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		if tok != "" {
			r.Header.Set("Authorization", "Bearer "+tok)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		var j struct{ Data map[string]any }
		json.Unmarshal(w.Body.Bytes(), &j)
		return w.Code, j.Data
	}
	if c, _ := call("POST", "/api/view", "", `{"v":"nope"}`); c != 400 {
		t.Fatalf("bad id: %d", c)
	}
	if c, _ := call("GET", "/api/admin/views", "", ""); c != 400 {
		t.Fatalf("stats without login: %d", c)
	}
	_, d := call("POST", "/api/login", "", `{"name":"admin","password":"testpw"}`)
	admin := d["token"].(string)
	_, d = call("POST", "/api/login", "", `{"name":"jane_smith","pin":"1234"}`)
	jane := d["token"].(string)
	if c, _ := call("GET", "/api/admin/views", jane, ""); c != 400 {
		t.Fatalf("stats as a trader: %d", c)
	}
	call("POST", "/api/view", "", `{"v":"0123456789abcdef"}`)
	call("POST", "/api/view", jane, `{"v":"1123456789abcdef"}`)
	call("POST", "/api/view", admin, `{"v":"2123456789abcdef"}`) // not counted
	c, d := call("GET", "/api/admin/views", admin, "")
	if c != 200 || d["now"] != 2.0 || d["nowIn"] != 1.0 {
		t.Fatalf("stats: %d %v", c, d)
	}
	if v := d["recent"].([]any)[0].(map[string]any); v["name"] != "jane_smith" {
		t.Fatalf("recent: %v", v)
	}
}
