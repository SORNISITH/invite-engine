// Package inviteengine:
//
//	invites := inviteengine.New(inviteengine.Config{Router: r, Auth: auth, DB: db.DB, Dialect: string(db.Dialect), GuestURL: "https://example.com/i/"})
//	err := invites.Init()
//
// Routes: /api/invites/events (host)  /api/invites/i/:code (guest)  /api/invites/door/:door (entrance)
// Custom: Config{FreePeople: 5, OnAnswer: tellHost, MayEdit: isDesigner}
package inviteengine

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	authapi "github.com/SORNISITH/auth-api"
	dbtable "github.com/SORNISITH/db-table"
	guardapi "github.com/SORNISITH/guard-api"
	"github.com/gin-gonic/gin"
)

// Event [Public]: one invitation.
type Event struct {
	ID        string `json:"id" db:"id,key,size=40"`
	UserID    string `json:"user_id,omitempty" db:"user_id,size=191,index"`
	Kind      string `json:"kind" db:"kind,size=50"` // "Wedding"
	Names     string `json:"names" db:"names,size=200"`
	NamesKm   string `json:"names_km" db:"names_km,size=200"`
	Hosts     string `json:"hosts" db:"hosts,size=500"` // the parents or the family
	HostsKm   string `json:"hosts_km" db:"hosts_km,size=500"`
	Intro     string `json:"intro" db:"intro,size=1000"`
	IntroKm   string `json:"intro_km" db:"intro_km,size=1000"`
	Day       string `json:"day" db:"day,size=10"`    // "2027-01-09"
	Clock     string `json:"clock" db:"clock,size=5"` // "17:00"
	Place     string `json:"place" db:"place,size=500"`
	PlaceKm   string `json:"place_km" db:"place_km,size=500"`
	Map       string `json:"map" db:"map,size=1000"`                 // "https://maps.app.goo.gl/..."
	Program   string `json:"program" db:"program"`                   // "# Evening | ពេលល្ងាច | Garden Hall | 2027-01-09\n17:00 | Dinner | ពិសាភោជនាហារ"
	Data      string `json:"data" db:"data"`                         // for your pages: design, colors, photos; guests can read it
	Door      string `json:"door,omitempty" db:"door,size=40,index"` // secret of the entrance link
	Premium   bool   `json:"premium" db:"premium"`                   // no FreePeople limit, open without a personal link
	Hidden    bool   `json:"hidden" db:"hidden"`                     // guests cannot open it, the data stays
	CloseIn   int64  `json:"close_in" db:"close_in"`                 // days after the event until it is closed, 0 = never
	EndsAt    int64  `json:"ends_at" db:"ends_at"`                   // Run deletes it then, 0 = never
	DeskSize  int64  `json:"desk_size" db:"desk_size"`               // chairs at one table
	CreatedAt int64  `json:"created_at" db:"created_at"`
}

// Guest [Public]: one guest or family with a personal link.
type Guest struct {
	Code       string `json:"code" db:"code,key,size=40"`
	EventID    string `json:"-" db:"event_id,size=40,index"`
	Name       string `json:"name" db:"name,size=100"`
	Team       string `json:"team" db:"team,size=100"` // "Family", "Work"
	Seats      int64  `json:"seats" db:"seats"`        // people who are invited
	Parts      string `json:"parts" db:"parts"`        // ceremonies, one in each line, "" = all
	Answer     string `json:"answer" db:"answer,size=3"`
	People     int64  `json:"people" db:"people"` // people who come
	Wish       string `json:"wish" db:"wish,size=500"`
	Hidden     bool   `json:"hidden" db:"hidden"` // the host has hidden the wish
	Closed     bool   `json:"closed" db:"closed"` // only this link is off
	Desk       int64  `json:"desk" db:"desk"`     // table, 0 = none
	SentAt     int64  `json:"sent_at" db:"sent_at"`
	SeenAt     int64  `json:"seen_at" db:"seen_at"`
	AnsweredAt int64  `json:"answered_at" db:"answered_at"`
	Arrived    int64  `json:"arrived" db:"arrived"`   // people at the entrance
	GiftUSD    int64  `json:"gift_usd" db:"gift_usd"` // cents
	GiftKHR    int64  `json:"gift_khr" db:"gift_khr"`
	GiftNote   string `json:"gift_note" db:"gift_note,size=200"`
	ArrivedAt  int64  `json:"arrived_at" db:"arrived_at"`
	CreatedAt  int64  `json:"created_at" db:"created_at"`
}

// Wish [Public]: a wish that other guests can read.
type Wish struct {
	Name string `json:"name"`
	Wish string `json:"wish"`
}

// Invitation [Public]: what one guest can see.
type Invitation struct {
	Event   Event  `json:"event"`   // only the ceremonies of the guest
	Program []Line `json:"program"` // Event.Program, ready to show
	Guest   *You   `json:"guest,omitempty"`
	Wishes  []Wish `json:"wishes"`
}

// You [Public]: the guest in an Invitation.
type You struct {
	Code   string `json:"code"`
	Name   string `json:"name"`
	Seats  int64  `json:"seats"`
	Answer string `json:"answer"`
	People int64  `json:"people"`
	Wish   string `json:"wish"`
	Desk   int64  `json:"desk"`
}

// Config [Public]: settings and dependencies.
type Config struct {
	Router      gin.IRouter                                 // r, or nil -> no routes
	Auth        authapi.Authenticator                       // required with Router
	DB          *sql.DB                                     // required
	Dialect     string                                      // "sqlite" (default) | "postgres" | "mysql"
	TablePrefix string                                      // "nz_invite_" (default)
	Prefix      string                                      // "/api/invites" (default)
	GuestURL    string                                      // "https://example.com/i/", required with Router; the code of the guest comes behind it
	FreePeople  int64                                       // 5 -> people on all normal invitations of one user; 0 (default) = no limit
	MaxGuests   int                                         // 2000 (default), for each invitation
	MaxEvents   int                                         // 20 (default), for each user
	Check       func(e *Event) error                        // own rules, the error is shown to the host
	MayEdit     func(user authapi.User, e Event) bool       // more people than the host: designers, admins
	OnAnswer    func(ctx context.Context, e Event, g Guest) // tell the host: email, Telegram
	Limit       gin.HandlerFunc                             // guardapi.Limit(60, 60) (default), for guests and entrance
	Logger      *slog.Logger                                // slog.Default() (default)
}

// Module [Public]: saves invitations, guests and answers.
type Module struct {
	config Config
	events dbtable.Table[Event]
	guests dbtable.Table[Guest]
}

// Error [Public]: a message for the user with its HTTP status.
type Error struct {
	Status  int
	Message string
}

// Error [Public]: returns the message.
func (e *Error) Error() string { return e.Message }

var (
	ErrNotFound error = &Error{http.StatusNotFound, "not found, check the link"}
	ErrClosed   error = &Error{http.StatusGone, "this invitation is closed"}
	ErrPersonal error = &Error{http.StatusForbidden, "every guest has a personal link"}
	ErrChanged  error = &Error{http.StatusConflict, "another phone has just saved this guest, open it again"}
)

// bad [Private]: a mistake in the input.
func bad(format string, args ...any) error {
	return &Error{http.StatusBadRequest, fmt.Sprintf(format, args...)}
}

// New [Public]: creates the module.
func New(config Config) *Module {
	if config.Dialect == "" {
		config.Dialect = "sqlite"
	}
	if config.TablePrefix == "" {
		config.TablePrefix = "nz_invite_"
	}
	if config.Prefix == "" {
		config.Prefix = "/api/invites"
	}
	if config.MaxGuests == 0 {
		config.MaxGuests = 2000
	}
	if config.MaxEvents == 0 {
		config.MaxEvents = 20
	}
	if config.Limit == nil {
		config.Limit = guardapi.Limit(60, 60)
	}
	if config.Logger == nil {
		config.Logger = slog.Default()
	}
	return &Module{
		config: config,
		events: dbtable.Table[Event]{DB: config.DB, Dialect: config.Dialect, Name: config.TablePrefix + "events"},
		guests: dbtable.Table[Guest]{DB: config.DB, Dialect: config.Dialect, Name: config.TablePrefix + "guests"},
	}
}

// Init [Public]: creates the tables and mounts the routes.
func (m *Module) Init() error {
	c := m.config
	if c.DB == nil || c.Router != nil && c.Auth == nil {
		return errors.New("invite-engine: DB is required, and Auth with Router")
	}
	if link, err := url.Parse(c.GuestURL); c.Router != nil && (err != nil || link.Host == "") {
		return errors.New("invite-engine: GuestURL is required with Router, like https://example.com/i/")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err := errors.Join(m.events.Sync(ctx), m.guests.Sync(ctx)); err != nil {
		return fmt.Errorf("invite-engine: %w", err)
	}
	if c.Router != nil {
		m.mount(c.Router.Group(c.Prefix))
	}
	return nil
}

// newID [Private]: returns a secret that nobody can guess.
func newID() string { return strings.ToLower(rand.Text()) }

// clean [Private]: removes letters that databases refuse and checks the length.
func clean(name string, text *string, most int) error {
	*text = strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(strings.ToValidUTF8(*text, ""), "\x00", ""), "\r\n", "\n"))
	if len([]rune(*text)) > most {
		return bad("%s: %d letters at most", name, most)
	}
	return nil
}

// one [Private]: returns the first row, or ErrNotFound.
func one[T any](rows []T, err error) (T, error) {
	var row T
	if err == nil && len(rows) == 0 {
		err = ErrNotFound
	}
	if err == nil {
		row = rows[0]
	}
	return row, err
}

// check [Private]: cleans and checks an event.
func (m *Module) check(e *Event) error {
	for _, field := range []struct {
		name string
		text *string
		most int
	}{{"kind", &e.Kind, 50}, {"names", &e.Names, 200}, {"names_km", &e.NamesKm, 200}, {"hosts", &e.Hosts, 500}, {"hosts_km", &e.HostsKm, 500}, {"intro", &e.Intro, 1000}, {"intro_km", &e.IntroKm, 1000},
		{"place", &e.Place, 500}, {"place_km", &e.PlaceKm, 500}, {"map", &e.Map, 1000}, {"program", &e.Program, 5000}, {"data", &e.Data, 20_000}} {
		if err := clean(field.name, field.text, field.most); err != nil {
			return err
		}
	}
	if e.Names == "" && e.NamesKm == "" {
		return bad("names is required")
	}
	if day, err := time.Parse(time.DateOnly, e.Day); err != nil || day.Year() < 2000 || day.Year() > 2200 {
		return bad("day: use a day like 2027-01-30")
	}
	if _, err := time.Parse("15:04", e.Clock); e.Clock != "" && (err != nil || len(e.Clock) != 5) {
		return bad("clock: use a time like 17:00")
	}
	if link, err := url.Parse(e.Map); e.Map != "" && (err != nil || link.Scheme != "https" || link.Host == "") {
		return bad("map: use a link with https://")
	}
	if e.CloseIn < 0 || e.CloseIn > 3650 {
		return bad("close_in: 0 to 3650 days")
	}
	if e.DeskSize == 0 {
		e.DeskSize = 10
	}
	if e.DeskSize < 1 || e.DeskSize > 100 {
		return bad("desk_size: 1 to 100 people")
	}
	if err := checkParts(e.Program); err != nil {
		return err
	}
	if m.config.Check != nil {
		if err := m.config.Check(e); err != nil {
			var known *Error
			if errors.As(err, &known) {
				return err
			}
			return bad("%s", err)
		}
	}
	return nil
}

// Create [Public]: saves a new invitation for e.UserID.
func (m *Module) Create(ctx context.Context, e Event) (Event, error) {
	if e.UserID == "" {
		return e, bad("user_id is required")
	}
	if err := m.check(&e); err != nil {
		return e, err
	}
	e.ID, e.Door, e.CreatedAt = newID(), newID(), time.Now().UnixMilli()
	return e, m.locked(ctx, e.UserID, func(m *Module) error {
		mine, err := m.Events(ctx, e.UserID)
		if err != nil {
			return err
		}
		if len(mine) >= m.config.MaxEvents {
			return bad("%d invitations at most, delete an old one", m.config.MaxEvents)
		}
		return m.events.Insert(ctx, e)
	})
}

// locked [Private]: runs fn with a module inside of a transaction, one at a time for each host.
func (m *Module) locked(ctx context.Context, userID string, fn func(m *Module) error) error {
	return dbtable.Locked(ctx, m.config.DB, m.config.Dialect, m.events.Name+" "+userID, func(tx dbtable.Conn) error {
		return fn(&Module{config: m.config, events: m.events.In(tx), guests: m.guests.In(tx)})
	})
}

// Event [Public]: returns an invitation.
func (m *Module) Event(ctx context.Context, id string) (Event, error) {
	return one(m.events.Find(ctx, "WHERE id = ?", id))
}

// Events [Public]: returns the invitations of a user, latest day first.
func (m *Module) Events(ctx context.Context, userID string) ([]Event, error) {
	return m.events.Find(ctx, "WHERE user_id = ? ORDER BY day DESC, id", userID)
}

// Change [Public]: changes texts, day, program, data, hidden, close_in and desk_size.
func (m *Module) Change(ctx context.Context, id string, change func(e *Event) error) (Event, error) {
	old, err := m.Event(ctx, id)
	if err != nil {
		return old, err
	}
	e := old
	if err := change(&e); err != nil {
		return old, err
	}
	e.ID, e.UserID, e.Door, e.Premium, e.EndsAt, e.CreatedAt = old.ID, old.UserID, old.Door, old.Premium, old.EndsAt, old.CreatedAt
	if err := m.check(&e); err != nil {
		return old, err
	}
	guests, err := m.guests.Find(ctx, "WHERE event_id = ? AND parts <> ''", id)
	if err != nil {
		return old, err
	}
	err = dbtable.Tx(ctx, m.config.DB, func(tx *sql.Tx) error {
		// A ceremony with a new name keeps its guests, one that guests need cannot go away.
		for _, g := range guests {
			parts, ok := MoveParts(g.Parts, Parts(old.Program), Parts(e.Program))
			if !ok {
				return bad("%s is invited only to: %s. Keep this ceremony, or change the guest first", g.Name, strings.ReplaceAll(g.Parts, "\n", ", "))
			}
			if parts == g.Parts {
				continue
			}
			if _, err := m.guests.In(tx).Exec(ctx, "UPDATE {t} SET parts = ? WHERE code = ?", parts, g.Code); err != nil {
				return err
			}
		}
		_, err := m.events.In(tx).Exec(ctx, `UPDATE {t} SET kind = ?, names = ?, names_km = ?, hosts = ?, hosts_km = ?, intro = ?, intro_km = ?, day = ?, clock = ?, place = ?, place_km = ?, map = ?, program = ?, data = ?, hidden = ?, close_in = ?, desk_size = ? WHERE id = ?`,
			e.Kind, e.Names, e.NamesKm, e.Hosts, e.HostsKm, e.Intro, e.IntroKm, e.Day, e.Clock, e.Place, e.PlaceKm, e.Map, e.Program, e.Data, e.Hidden, e.CloseIn, e.DeskSize, id)
		return err
	})
	if err != nil {
		return old, err
	}
	return e, nil
}

// SetPremium [Public]: switches premium on or off, for example after a payment.
func (m *Module) SetPremium(ctx context.Context, id string, on bool) error {
	if _, err := m.Event(ctx, id); err != nil {
		return err
	}
	_, err := m.events.Exec(ctx, "UPDATE {t} SET premium = ? WHERE id = ?", on, id)
	return err
}

// NewDoor [Public]: makes a new secret for the entrance, the old link stops.
func (m *Module) NewDoor(ctx context.Context, id string) (string, error) {
	if _, err := m.Event(ctx, id); err != nil {
		return "", err
	}
	door := newID()
	_, err := m.events.Exec(ctx, "UPDATE {t} SET door = ? WHERE id = ?", door, id)
	return door, err
}

// Delete [Public]: deletes an invitation with its guests.
func (m *Module) Delete(ctx context.Context, id string) error {
	return dbtable.Tx(ctx, m.config.DB, func(tx *sql.Tx) error {
		_, err := m.guests.In(tx).Exec(ctx, "DELETE FROM {t} WHERE event_id = ?", id)
		if err == nil {
			_, err = m.events.In(tx).Exec(ctx, "DELETE FROM {t} WHERE id = ?", id)
		}
		return err
	})
}

// DeleteUser [Public]: deletes all invitations of a user, for authapi.Config.OnDelete.
func (m *Module) DeleteUser(ctx context.Context, userID string) error {
	events, err := m.Events(ctx, userID)
	for _, e := range events {
		err = errors.Join(err, m.Delete(ctx, e.ID))
	}
	return err
}

// Run [Public]: deletes invitations after EndsAt, for jobs.Every("invites", time.Hour, invites.Run).
func (m *Module) Run(ctx context.Context) error {
	events, err := m.events.Find(ctx, "WHERE ends_at > ? AND ends_at < ?", 0, time.Now().UnixMilli())
	for _, e := range events {
		err = errors.Join(err, m.Delete(ctx, e.ID))
	}
	return err
}

// closed [Private]: tells if guests cannot open the invitation any more.
func (e Event) closed() bool {
	day, err := time.ParseInLocation(time.DateOnly, e.Day, time.Local)
	return e.Hidden || e.EndsAt > 0 && time.Now().UnixMilli() > e.EndsAt || e.CloseIn > 0 && err == nil && time.Now().After(day.AddDate(0, 0, int(e.CloseIn)+1))
}

// Guests [Public]: returns the guests of an invitation by group and name.
func (m *Module) Guests(ctx context.Context, eventID string) ([]Guest, error) {
	return m.guests.Find(ctx, "WHERE event_id = ? ORDER BY team, name, code", eventID)
}

// Guest [Public]: returns the guest of a link and the invitation.
func (m *Module) Guest(ctx context.Context, code string) (Guest, Event, error) {
	g, err := one(m.guests.Find(ctx, "WHERE code = ?", code))
	if err != nil {
		return g, Event{}, err
	}
	e, err := m.Event(ctx, g.EventID)
	return g, e, err
}

// checkGuest [Private]: cleans and checks what the host writes.
func checkGuest(g *Guest, e Event) error {
	if err := errors.Join(clean("name", &g.Name, 100), clean("team", &g.Team, 100)); err != nil {
		return err
	}
	if g.Name == "" {
		return bad("name is required")
	}
	if g.Seats < 1 || g.Seats > 50 {
		return bad("%s: seats is 1 to 50", g.Name)
	}
	if g.Desk < 0 || g.Desk > maxDesks {
		return bad("%s: desk is 0 to %d", g.Name, maxDesks)
	}
	var err error
	g.Parts, err = pickParts(g.Parts, Parts(e.Program))
	return err
}

// room [Private]: checks the limits before people are added; inside of m.locked.
func (m *Module) room(ctx context.Context, e Event, rows int, people int64) error {
	old, err := m.Guests(ctx, e.ID)
	if err != nil {
		return err
	}
	if len(old)+rows > m.config.MaxGuests {
		return bad("%d guests at most", m.config.MaxGuests)
	}
	if e.Premium || m.config.FreePeople == 0 {
		return nil
	}
	events, err := m.Events(ctx, e.UserID)
	have := int64(0)
	for _, other := range events {
		if other.Premium {
			continue
		}
		guests, findError := m.Guests(ctx, other.ID)
		err = errors.Join(err, findError)
		for _, g := range guests {
			have += g.Seats
		}
	}
	if err == nil && have+people > m.config.FreePeople {
		return &Error{http.StatusPaymentRequired, fmt.Sprintf("without premium you can invite %d people, you have %d already", m.config.FreePeople, have)}
	}
	return err
}

// Invite [Public]: adds guests, all or none; Seats 0 = 1.
func (m *Module) Invite(ctx context.Context, eventID string, guests []Guest) ([]Guest, error) {
	e, err := m.Event(ctx, eventID)
	if err != nil {
		return nil, err
	}
	added, people := make([]Guest, len(guests)), int64(0)
	for i, in := range guests {
		g := Guest{Code: newID(), EventID: e.ID, Name: in.Name, Team: in.Team, Seats: in.Seats, Parts: in.Parts, Desk: in.Desk, CreatedAt: time.Now().UnixMilli()}
		if g.Seats == 0 {
			g.Seats = 1
		}
		if err := checkGuest(&g, e); err != nil {
			return nil, err
		}
		added[i], people = g, people+g.Seats
	}
	return added, m.locked(ctx, e.UserID, func(m *Module) error {
		if err := m.room(ctx, e, len(added), people); err != nil {
			return err
		}
		for _, g := range added {
			if err := m.guests.Insert(ctx, g); err != nil {
				return err
			}
		}
		return nil
	})
}

// ChangeGuest [Public]: changes name, team, seats, parts, desk, hidden, closed and sent_at of a guest.
func (m *Module) ChangeGuest(ctx context.Context, eventID, code string, change func(g *Guest) error) (Guest, error) {
	g, e, err := m.Guest(ctx, code)
	if err == nil && e.ID != eventID {
		err = ErrNotFound
	}
	if err != nil {
		return Guest{}, err
	}
	err = m.locked(ctx, e.UserID, func(m *Module) error {
		if g, e, err = m.Guest(ctx, code); err != nil {
			return err
		}
		seats := g.Seats
		if err := change(&g); err != nil {
			return err
		}
		if err := checkGuest(&g, e); err != nil {
			return err
		}
		if g.Seats > seats {
			if err := m.room(ctx, e, 0, g.Seats-seats); err != nil {
				return err
			}
		}
		// The answer stays free for the guest, who can send it at the same time.
		if _, err := m.guests.Exec(ctx, "UPDATE {t} SET name = ?, team = ?, seats = ?, parts = ?, desk = ?, hidden = ?, closed = ?, sent_at = ?, people = CASE WHEN people > ? THEN ? ELSE people END WHERE code = ?",
			g.Name, g.Team, g.Seats, g.Parts, g.Desk, g.Hidden, g.Closed, g.SentAt, g.Seats, g.Seats, code); err != nil {
			return err
		}
		g, _, err = m.Guest(ctx, code)
		return err
	})
	return g, err
}

// RemoveGuest [Public]: deletes a guest, the link stops.
func (m *Module) RemoveGuest(ctx context.Context, eventID, code string) error {
	n, err := m.guests.Exec(ctx, "DELETE FROM {t} WHERE code = ? AND event_id = ?", code, eventID)
	if err == nil && n == 0 {
		err = ErrNotFound
	}
	return err
}

// invitation [Private]: an event without the things that only the host may see.
func invitation(e Event) Invitation {
	e.UserID, e.Door = "", ""
	return Invitation{Event: e, Program: Lines(e.Program), Wishes: []Wish{}}
}

// Open [Public]: returns the invitation behind a personal link.
func (m *Module) Open(ctx context.Context, code string) (Invitation, error) {
	g, e, err := m.Guest(ctx, code)
	if err == nil && (g.Closed || e.closed()) {
		err = ErrClosed
	}
	if err != nil {
		return Invitation{}, err
	}
	wishes, err := m.guests.Find(ctx, "WHERE event_id = ? AND wish <> '' AND hidden = ? ORDER BY answered_at DESC, code LIMIT 60", e.ID, false)
	v := invitation(Only(e, g.Parts))
	v.Guest = &You{Code: g.Code, Name: g.Name, Seats: g.Seats, Answer: g.Answer, People: g.People, Wish: g.Wish}
	if g.Answer == "yes" {
		v.Guest.Desk = g.Desk
	}
	for _, w := range wishes {
		v.Wishes = append(v.Wishes, Wish{w.Name, w.Wish})
	}
	return v, err
}

// OpenEvent [Public]: returns an invitation without a personal link, only when no limit would be avoided.
func (m *Module) OpenEvent(ctx context.Context, id string) (Invitation, error) {
	e, err := m.Event(ctx, id)
	switch {
	case err != nil:
	case e.closed():
		err = ErrClosed
	case !e.Premium && m.config.FreePeople > 0:
		err = ErrPersonal
	}
	if err != nil {
		return Invitation{}, err
	}
	return invitation(e), nil
}

// Answer [Public]: saves "yes" or "no", the number of people and a wish.
func (m *Module) Answer(ctx context.Context, code, answer string, people int64, wish string) error {
	g, e, err := m.Guest(ctx, code)
	if err == nil && (g.Closed || e.closed()) {
		err = ErrClosed
	}
	if err == nil {
		err = clean("wish", &wish, 500)
	}
	if err != nil {
		return err
	}
	switch {
	case answer == "no":
		people = 0
	case answer != "yes":
		return bad(`answer is "yes" or "no"`)
	case people < 1 || people > g.Seats:
		return bad("people is 1 to %d", g.Seats)
	}
	now := time.Now().UnixMilli()
	if _, err := m.guests.Exec(ctx, "UPDATE {t} SET answer = ?, people = ?, wish = ?, answered_at = ?, seen_at = CASE WHEN seen_at = 0 THEN ? ELSE seen_at END WHERE code = ?", answer, people, wish, now, now, code); err != nil {
		return err
	}
	if m.config.OnAnswer != nil {
		g.Answer, g.People, g.Wish, g.AnsweredAt = answer, people, wish, now
		m.config.OnAnswer(context.WithoutCancel(ctx), e, g)
	}
	return nil
}

// Seen [Public]: saves when the guest has opened the invitation the first time.
func (m *Module) Seen(ctx context.Context, code string) error {
	if g, e, err := m.Guest(ctx, code); err != nil {
		return err
	} else if g.Closed || e.closed() {
		return ErrClosed
	}
	_, err := m.guests.Exec(ctx, "UPDATE {t} SET seen_at = ? WHERE code = ? AND seen_at = ?", time.Now().UnixMilli(), code, 0)
	return err
}

// Door [Public]: returns the invitation behind the secret of the entrance.
func (m *Module) Door(ctx context.Context, door string) (Event, error) {
	return one(m.events.Find(ctx, "WHERE door = ?", door))
}

// Arrive [Public]: saves people and gift at the entrance; seen = ArrivedAt of the guest that was read, a newer one gives ErrChanged.
func (m *Module) Arrive(ctx context.Context, eventID, code string, seen int64, in Guest) (Guest, error) {
	g, e, err := m.Guest(ctx, code)
	if err == nil && e.ID != eventID {
		err = ErrNotFound
	}
	if err == nil {
		err = clean("gift_note", &in.GiftNote, 200)
	}
	if err != nil {
		return Guest{}, err
	}
	const most = 1_000_000_000_000
	if in.Arrived < 0 || in.Arrived > 50 || in.GiftUSD < 0 || in.GiftKHR < 0 || in.GiftUSD > most || in.GiftKHR > most {
		return g, bad("arrived is 0 to 50, a gift is not below 0")
	}
	g.Arrived, g.GiftUSD, g.GiftKHR, g.GiftNote, g.ArrivedAt = in.Arrived, in.GiftUSD, in.GiftKHR, in.GiftNote, max(time.Now().UnixMilli(), g.ArrivedAt+1)
	n, err := m.guests.Exec(ctx, "UPDATE {t} SET arrived = ?, gift_usd = ?, gift_khr = ?, gift_note = ?, arrived_at = ? WHERE code = ? AND arrived_at = ?", g.Arrived, g.GiftUSD, g.GiftKHR, g.GiftNote, g.ArrivedAt, code, seen)
	if err == nil && n == 0 {
		err = ErrChanged
	}
	return g, err
}

// FillDesks [Public]: gives a table to all guests without one, groups stay together when they fit.
func (m *Module) FillDesks(ctx context.Context, eventID string) error {
	e, err := m.Event(ctx, eventID)
	if err != nil {
		return err
	}
	guests, err := m.Guests(ctx, eventID)
	if err != nil {
		return err
	}
	old := slices.Clone(guests)
	FillDesks(guests, max(e.DeskSize, 1))
	return dbtable.Tx(ctx, m.config.DB, func(tx *sql.Tx) error {
		for i, g := range guests {
			if g.Desk == old[i].Desk {
				continue
			}
			if _, err := m.guests.In(tx).Exec(ctx, "UPDATE {t} SET desk = ? WHERE code = ?", g.Desk, g.Code); err != nil {
				return err
			}
		}
		return nil
	})
}

// ClearDesks [Public]: takes the tables of all guests away.
func (m *Module) ClearDesks(ctx context.Context, eventID string) error {
	_, err := m.guests.Exec(ctx, "UPDATE {t} SET desk = ? WHERE event_id = ?", 0, eventID)
	return err
}
