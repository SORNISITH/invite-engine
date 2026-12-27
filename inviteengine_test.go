package inviteengine

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	authapi "github.com/SORNISITH/auth-api"
	dbconnector "github.com/SORNISITH/db-connector"
	"github.com/gin-gonic/gin"
)

type headerAuth struct{}

func (headerAuth) CurrentUser(c *gin.Context) (authapi.User, bool) {
	id := c.GetHeader("X-User")
	return authapi.User{ID: id}, id != ""
}
func (headerAuth) InjectUser() gin.HandlerFunc { return func(*gin.Context) {} }
func (a headerAuth) RequireAuth() gin.HandlerFunc {
	return func(c *gin.Context) {
		if _, ok := a.CurrentUser(c); !ok {
			c.AbortWithStatus(http.StatusUnauthorized)
		}
	}
}

func open(t *testing.T, dialect, dsn string, config Config) (*Module, func(user, method, path, body string, status int, into any) string) {
	gin.SetMode(gin.TestMode)
	db, err := dbconnector.Open(context.Background(), dbconnector.Config{Dialect: dbconnector.Dialect(dialect), DSN: dsn})
	if err != nil {
		t.Fatal(err)
	}
	r := gin.New()
	config.Router, config.Auth, config.DB, config.Dialect, config.GuestURL = r, headerAuth{}, db.DB, dialect, "https://example.com/i/"
	config.Limit = func(*gin.Context) {}
	config.TablePrefix = "t" + strings.ToLower(newID()[:8]) + "_"
	m := New(config)
	t.Cleanup(func() {
		for _, table := range []string{"events", "guests"} {
			_, _ = db.DB.Exec("DROP TABLE " + config.TablePrefix + table)
		}
		db.Close()
	})
	if err := m.Init(); err != nil {
		t.Fatal(err)
	}
	return m, func(user, method, path, body string, status int, into any) string {
		t.Helper()
		q := httptest.NewRequest(method, "/api/invites"+path, strings.NewReader(body))
		q.Header.Set("X-User", user)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, q)
		if w.Code != status {
			t.Fatalf("%s %s: %d, want %d: %s", method, path, w.Code, status, w.Body)
		}
		if into != nil {
			if err := json.Unmarshal(w.Body.Bytes(), into); err != nil {
				t.Fatal(err)
			}
		}
		return w.Body.String()
	}
}

func each(t *testing.T, run func(t *testing.T, dialect, dsn string)) {
	t.Run("sqlite", func(t *testing.T) { run(t, "sqlite", filepath.Join(t.TempDir(), "a.db")) })
	for dialect, name := range map[string]string{"postgres": "INVITE_POSTGRES_DSN", "mysql": "INVITE_MYSQL_DSN"} {
		t.Run(dialect, func(t *testing.T) {
			if os.Getenv(name) == "" {
				t.Skip("set ", name)
			}
			run(t, dialect, os.Getenv(name))
		})
	}
}

const wedding = `{"kind":"Wedding","names":"Dara & Sophea","day":"2030-01-05","clock":"07:00","place":"Home","map":"https://maps.example.com/1","premium":true,"ends_at":5,"data":"{\"design\":\"silk\"}",
"program":"Welcome\n# Morning | ពេលព្រឹក\n07:00 | Procession\n# Evening | ពេលល្ងាច | Garden Hall | 2030-01-06\n17:00 | Dinner | ពិសាភោជនាហារ"}`

func TestStory(t *testing.T) {
	each(t, func(t *testing.T, dialect, dsn string) {
		var heard Guest
		m, do := open(t, dialect, dsn, Config{OnAnswer: func(_ context.Context, _ Event, g Guest) { heard = g }})
		ctx := context.Background()
		var e Event
		do("", "GET", "/events", "", 401, nil)
		do("ann", "POST", "/events", `{"names":"x","day":"soon"}`, 400, nil)
		do("ann", "POST", "/events", wedding, 200, &e)
		if e.Premium || e.EndsAt != 0 || e.UserID != "ann" || e.Door == "" {
			t.Fatalf("the user set protected fields: %+v", e)
		}
		path := "/events/" + e.ID
		do("eve", "GET", path, "", 404, nil)
		do("eve", "PUT", path, `{}`, 404, nil)

		var guests []Guest
		do("ann", "POST", path+"/guests", `{"guests":[{"name":"Bopha","seats":4},{"name":"Bad","parts":"Night"}]}`, 400, nil)
		do("ann", "POST", path+"/guests", `{"guests":[{"name":"Bopha","team":"Family","seats":4,"answer":"yes"},{"name":"=Visal","team":"Work","parts":"Evening"},{"name":"Chan"}]}`, 200, &guests)
		if len(guests) != 3 || guests[0].Answer != "" || guests[2].Seats != 1 {
			t.Fatalf("%+v", guests)
		}
		bopha, visal := "/i/"+guests[0].Code, "/i/"+guests[1].Code

		var v Invitation
		text := do("", "GET", visal, "", 200, &v)
		if strings.Contains(text, "Procession") || strings.Contains(text, e.Door) || strings.Contains(text, "ann") || v.Event.Place != "Garden Hall" || v.Event.Day != "2030-01-06" || v.Event.Clock != "17:00" || len(v.Program) != 3 {
			t.Errorf("the guest of the evening sees: %s", text)
		}
		do("", "GET", "/i/nobody", "", 404, nil)
		do("", "POST", bopha+"/answer", `{"answer":"maybe"}`, 400, nil)
		do("", "POST", bopha+"/answer", `{"answer":"yes","people":5}`, 400, nil)
		do("", "POST", bopha+"/answer", `{"answer":"yes","people":3,"wish":"Be happy"}`, 204, nil)
		if heard.People != 3 {
			t.Error("OnAnswer did not run")
		}
		do("", "POST", visal+"/seen", ``, 204, nil)
		if do("", "GET", visal, "", 200, &v); len(v.Wishes) != 1 || v.Wishes[0].Wish != "Be happy" {
			t.Errorf("wishes: %+v", v.Wishes)
		}
		do("ann", "PUT", path+"/guests/"+guests[0].Code, `{"hidden":true,"sent":true,"seats":2}`, 200, &guests[0])
		if g := guests[0]; g.People != 2 || g.SentAt == 0 || g.Name != "Bopha" || g.Answer != "yes" {
			t.Errorf("changed guest: %+v", g)
		}
		if do("", "GET", visal, "", 200, &v); len(v.Wishes) != 0 {
			t.Error("a hidden wish is open")
		}
		var list struct {
			Totals     Totals
			Ceremonies map[string]int64
		}
		do("ann", "GET", path+"/guests", "", 200, &list)
		if list.Totals.People != 2 || list.Totals.Open != 2 || list.Totals.Seen != 2 || list.Ceremonies["Evening"] != 2 {
			t.Errorf("%+v", list)
		}

		do("ann", "PUT", path, `{"program":"# Morning\n07:00 | Procession"}`, 400, nil)
		do("ann", "PUT", path, `{"program":"# Morning\n07:00 | Procession\n# Night\n17:00 | Dinner","door":"known","premium":true}`, 200, &e)
		if e.Door == "known" || e.Premium || e.Place != "Home" {
			t.Errorf("changed event: %+v", e)
		}
		if g, _, _ := m.Guest(ctx, guests[1].Code); g.Parts != "Night" {
			t.Errorf("the ceremony has a new name, the guest has %q", g.Parts)
		}

		do("ann", "POST", path+"/desks", `{"do":"fill"}`, 200, &guests)
		for _, g := range guests {
			if g.Desk == 0 {
				t.Errorf("no table: %+v", g)
			}
		}
		if csv := do("ann", "GET", path+"/guests.csv", "", 200, nil); !strings.Contains(csv, "'=Visal") || !strings.Contains(csv, "https://example.com"+bopha) {
			t.Error(csv)
		}
		if ics := do("", "GET", visal+"/event.ics", "", 200, nil); !strings.Contains(ics, "DTSTART:20300105T170000") {
			t.Error(ics)
		}
		if png := do("", "GET", visal+"/qr.png", "", 200, nil); !strings.HasPrefix(png, "\x89PNG") {
			t.Error("no QR")
		}

		door := "/door/" + e.Door
		do("", "GET", "/door/wrong", "", 404, nil)
		do("", "PUT", door+bopha[2:], `{"arrived":2}`, 404, nil)
		at := strings.Replace(bopha, "/i/", "/guests/", 1)
		do("", "PUT", door+at, `{"arrived":2,"gift_usd":5000,"arrived_at":0}`, 200, nil)
		do("", "PUT", door+at, `{"arrived":1,"arrived_at":0}`, 409, nil)
		do("", "POST", door+"/guests", `{"name":"Uncle"}`, 200, nil)
		if text := do("", "GET", door+"?q=bop", "", 200, nil); !strings.Contains(text, `"arrived":2`) || !strings.Contains(text, "Bopha") || strings.Contains(text, "Uncle") {
			t.Error(text)
		}
		do("ann", "POST", path+"/door", "", 200, nil)
		do("", "GET", door, "", 404, nil)

		do("ann", "PUT", path+"/guests/"+visal[3:], `{"closed":true}`, 200, nil)
		do("", "GET", visal, "", 410, nil)
		do("", "GET", "/e/"+e.ID, "", 200, nil)
		do("ann", "PUT", path, `{"hidden":true}`, 200, nil)
		do("", "GET", bopha, "", 410, nil)
		do("", "POST", bopha+"/answer", `{"answer":"no"}`, 410, nil)
		do("ann", "DELETE", path, "", 204, nil)
		do("", "GET", bopha, "", 404, nil)

		old, err := m.Create(ctx, Event{UserID: "try", Names: "Test", Day: "2030-01-01", EndsAt: time.Now().UnixMilli() - 1})
		if err != nil || m.Run(ctx) != nil {
			t.Fatal(err)
		}
		if _, err := m.Event(ctx, old.ID); !errors.Is(err, ErrNotFound) {
			t.Error("Run keeps old tests")
		}
	})
}

func TestLimits(t *testing.T) {
	each(t, func(t *testing.T, dialect, dsn string) {
		m, do := open(t, dialect, dsn, Config{FreePeople: 5, MaxEvents: 2, MayEdit: func(u authapi.User, e Event) bool { return u.ID == "designer" && e.Premium }})
		ctx := context.Background()
		var one, two Event
		do("ann", "POST", "/events", wedding, 200, &one)
		do("ann", "POST", "/events", wedding, 200, &two)
		do("ann", "POST", "/events", wedding, 400, nil)
		var wait sync.WaitGroup
		for _, e := range []Event{one, two, one, two, one, two, one, two} {
			wait.Go(func() { _, _ = m.Invite(ctx, e.ID, []Guest{{Name: "Guest", Seats: 1}}) })
		}
		wait.Wait()
		a, _ := m.Guests(ctx, one.ID)
		b, _ := m.Guests(ctx, two.ID)
		if len(a)+len(b) != 5 {
			t.Fatalf("%d free guests, want 5", len(a)+len(b))
		}
		guest := append(a, b...)[0]
		do("ann", "PUT", "/events/"+guest.EventID+"/guests/"+guest.Code, `{"seats":2}`, 402, nil)
		do("", "GET", "/e/"+one.ID, "", 403, nil)
		do("designer", "GET", "/events/"+one.ID, "", 404, nil)
		if err := m.SetPremium(ctx, one.ID, true); err != nil {
			t.Fatal(err)
		}
		do("designer", "GET", "/events/"+one.ID, "", 200, nil)
		do("", "GET", "/e/"+one.ID, "", 200, nil)
		do("ann", "POST", "/events/"+one.ID+"/guests", `{"guests":[{"name":"Many","seats":50}]}`, 200, nil)
		if err := m.DeleteUser(ctx, "ann"); err != nil {
			t.Fatal(err)
		}
		if _, _, err := m.Guest(ctx, guest.Code); !errors.Is(err, ErrNotFound) {
			t.Error("the guests of a deleted user stay")
		}
	})
}

func TestFillDesks(t *testing.T) {
	guests := []Guest{{Name: "a", Team: "Family", Seats: 4}, {Name: "b", Team: "Family", Seats: 4}, {Name: "c", Team: "Work", Seats: 3}, {Name: "d", Seats: 2}, {Name: "e", Answer: "no", Seats: 2}}
	FillDesks(guests, 10)
	if guests[0].Desk != guests[1].Desk || guests[2].Desk == guests[0].Desk || guests[3].Desk != 1 || guests[4].Desk != 0 {
		t.Errorf("%+v", guests)
	}
}
