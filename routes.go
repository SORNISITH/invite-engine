package inviteengine

import (
	"encoding/csv"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/SORNISITH/kit"
	"github.com/gin-gonic/gin"
	"rsc.io/qr"
)

// mount [Private]: adds all routes.
func (m *Module) mount(r *gin.RouterGroup) {
	host := r.Group("/events", m.config.Auth.RequireAuth())
	host.GET("", m.handleEvents)
	host.POST("", m.handleCreate)
	host.GET("/:id", m.handleEvent)
	host.PUT("/:id", m.handleChange)
	host.DELETE("/:id", m.handleDelete)
	host.POST("/:id/door", m.handleNewDoor)
	host.POST("/:id/desks", m.handleDesks)
	host.GET("/:id/guests", m.handleGuests)
	host.POST("/:id/guests", m.handleInvite)
	host.GET("/:id/guests.csv", m.handleExport)
	host.PUT("/:id/guests/:code", m.handleChangeGuest)
	host.DELETE("/:id/guests/:code", m.handleRemoveGuest)
	guest := r.Group("", m.config.Limit)
	guest.GET("/e/:id", m.handleOpenEvent)
	guest.GET("/i/:code", m.handleOpen)
	guest.POST("/i/:code/answer", m.handleAnswer)
	guest.POST("/i/:code/seen", m.handleSeen)
	guest.GET("/i/:code/event.ics", m.handleCalendar)
	guest.GET("/i/:code/qr.png", m.handleQR)
	guest.GET("/door/:door", m.handleDoor)
	guest.POST("/door/:door/guests", m.handleWalkIn)
	guest.GET("/door/:door/guests/:code", m.handleDoorGuest)
	guest.PUT("/door/:door/guests/:code", m.handleArrive)
}

// answer [Private]: writes the value, or the error.
func (m *Module) answer(c *gin.Context, value any, err error) {
	c.Header("Cache-Control", "no-store")
	c.Header("X-Robots-Tag", "noindex")
	var refused *Error
	switch {
	case errors.As(err, &refused):
		c.JSON(refused.Status, gin.H{"error": refused.Message})
	case err != nil:
		m.config.Logger.Error("invite-engine: "+c.Request.Method+" "+c.FullPath(), "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "something went wrong, try again"})
	case value == nil:
		c.Status(http.StatusNoContent)
	default:
		c.JSON(http.StatusOK, value)
	}
}

// body [Private]: reads the JSON body, or answers 400.
func body(c *gin.Context, into any) bool {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20)
	if err := c.ShouldBindJSON(into); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid JSON body"})
		return false
	}
	return true
}

// mine [Private]: returns an event that the user may edit, or answers 404.
func (m *Module) mine(c *gin.Context) (Event, bool) {
	e, err := m.Event(c.Request.Context(), c.Param("id"))
	user, ok := m.config.Auth.CurrentUser(c)
	if err == nil && (!ok || user.ID != e.UserID && (m.config.MayEdit == nil || !m.config.MayEdit(user, e))) {
		err = ErrNotFound
	}
	if err != nil {
		m.answer(c, nil, err)
		return e, false
	}
	return e, true
}

// handleEvents [Route]: GET /api/invites/events
func (m *Module) handleEvents(c *gin.Context) {
	user, _ := m.config.Auth.CurrentUser(c)
	events, err := m.Events(c.Request.Context(), user.ID)
	m.answer(c, events, err)
}

// handleCreate [Route]: POST /api/invites/events
func (m *Module) handleCreate(c *gin.Context) {
	var e Event
	if body(c, &e) {
		user, _ := m.config.Auth.CurrentUser(c)
		e.UserID, e.Premium, e.EndsAt = user.ID, false, 0
		e, err := m.Create(c.Request.Context(), e)
		m.answer(c, e, err)
	}
}

// handleEvent [Route]: GET /api/invites/events/:id
func (m *Module) handleEvent(c *gin.Context) {
	if e, ok := m.mine(c); ok {
		m.answer(c, gin.H{"event": e, "program": Lines(e.Program), "ceremonies": append([]string{}, Parts(e.Program)...), "closed": e.closed()}, nil)
	}
}

// handleChange [Route]: PUT /api/invites/events/:id
func (m *Module) handleChange(c *gin.Context) {
	old, ok := m.mine(c)
	if !ok {
		return
	}
	// Fields that are not in the JSON keep their value.
	in := old
	if body(c, &in) {
		e, err := m.Change(c.Request.Context(), old.ID, func(e *Event) error { *e = in; return nil })
		m.answer(c, e, err)
	}
}

// handleDelete [Route]: DELETE /api/invites/events/:id
func (m *Module) handleDelete(c *gin.Context) {
	if e, ok := m.mine(c); ok {
		m.answer(c, nil, m.Delete(c.Request.Context(), e.ID))
	}
}

// handleNewDoor [Route]: POST /api/invites/events/:id/door
func (m *Module) handleNewDoor(c *gin.Context) {
	if e, ok := m.mine(c); ok {
		door, err := m.NewDoor(c.Request.Context(), e.ID)
		m.answer(c, gin.H{"door": door}, err)
	}
}

// Totals [Public]: the numbers above a guest list.
type Totals struct {
	Guests  int64 `json:"guests"`
	Sent    int64 `json:"sent"`
	Seen    int64 `json:"seen"`
	Yes     int64 `json:"yes"`
	No      int64 `json:"no"`
	Open    int64 `json:"open"`   // no answer yet
	People  int64 `json:"people"` // who come
	Arrived int64 `json:"arrived"`
	GiftUSD int64 `json:"gift_usd"`
	GiftKHR int64 `json:"gift_khr"`
}

// Count [Public]: returns the totals of a guest list.
func Count(guests []Guest) Totals {
	sum := Totals{Guests: int64(len(guests))}
	for _, g := range guests {
		switch g.Answer {
		case "yes":
			sum.Yes++
			sum.People += g.People
		case "no":
			sum.No++
		default:
			sum.Open++
		}
		if g.SentAt > 0 {
			sum.Sent++
		}
		if g.SeenAt > 0 {
			sum.Seen++
		}
		sum.Arrived += g.Arrived
		sum.GiftUSD += g.GiftUSD
		sum.GiftKHR += g.GiftKHR
	}
	return sum
}

// handleGuests [Route]: GET /api/invites/events/:id/guests
func (m *Module) handleGuests(c *gin.Context) {
	e, ok := m.mine(c)
	if !ok {
		return
	}
	guests, err := m.Guests(c.Request.Context(), e.ID)
	coming := map[string]int64{} // people for each ceremony
	for _, name := range Parts(e.Program) {
		coming[name] = 0
		for _, g := range guests {
			if g.Answer == "yes" && invitedTo(g.Parts, name) {
				coming[name] += g.People
			}
		}
	}
	m.answer(c, gin.H{"guests": guests, "totals": Count(guests), "ceremonies": coming, "guest_url": m.config.GuestURL}, err)
}

// handleInvite [Route]: POST /api/invites/events/:id/guests
func (m *Module) handleInvite(c *gin.Context) {
	e, ok := m.mine(c)
	var in struct{ Guests []Guest }
	if ok && body(c, &in) {
		guests, err := m.Invite(c.Request.Context(), e.ID, in.Guests)
		m.answer(c, guests, err)
	}
}

// handleChangeGuest [Route]: PUT /api/invites/events/:id/guests/:code
func (m *Module) handleChangeGuest(c *gin.Context) {
	e, ok := m.mine(c)
	var in struct {
		Name, Team, Parts    *string
		Seats, Desk          *int64
		Hidden, Closed, Sent *bool
	}
	if !ok || !body(c, &in) {
		return
	}
	g, err := m.ChangeGuest(c.Request.Context(), e.ID, c.Param("code"), func(g *Guest) error {
		set(&g.Name, in.Name)
		set(&g.Team, in.Team)
		set(&g.Parts, in.Parts)
		set(&g.Seats, in.Seats)
		set(&g.Desk, in.Desk)
		set(&g.Hidden, in.Hidden)
		set(&g.Closed, in.Closed)
		if in.Sent != nil {
			if g.SentAt = 0; *in.Sent {
				g.SentAt = time.Now().UnixMilli()
			}
		}
		return nil
	})
	m.answer(c, g, err)
}

// set [Private]: takes a new value when there is one.
func set[T any](field, value *T) {
	if value != nil {
		*field = *value
	}
}

// handleRemoveGuest [Route]: DELETE /api/invites/events/:id/guests/:code
func (m *Module) handleRemoveGuest(c *gin.Context) {
	if e, ok := m.mine(c); ok {
		m.answer(c, nil, m.RemoveGuest(c.Request.Context(), e.ID, c.Param("code")))
	}
}

// handleDesks [Route]: POST /api/invites/events/:id/desks
func (m *Module) handleDesks(c *gin.Context) {
	e, ok := m.mine(c)
	var in struct{ Do string }
	if !ok || !body(c, &in) {
		return
	}
	var err error
	switch in.Do {
	case "fill":
		err = m.FillDesks(c.Request.Context(), e.ID)
	case "clear":
		err = m.ClearDesks(c.Request.Context(), e.ID)
	default:
		err = bad(`do is "fill" or "clear"`)
	}
	if err != nil {
		m.answer(c, nil, err)
		return
	}
	guests, err := m.Guests(c.Request.Context(), e.ID)
	m.answer(c, guests, err)
}

// handleExport [Route]: GET /api/invites/events/:id/guests.csv
func (m *Module) handleExport(c *gin.Context) {
	e, ok := m.mine(c)
	if !ok {
		return
	}
	guests, err := m.Guests(c.Request.Context(), e.ID)
	if err != nil {
		m.answer(c, nil, err)
		return
	}
	c.Header("Content-Disposition", `attachment; filename="guests.csv"`)
	c.Header("Content-Type", "text/csv; charset=utf-8")
	c.Header("Cache-Control", "no-store")
	_, _ = c.Writer.WriteString("\ufeff") // Excel needs it to read Khmer
	number := func(n int64) string { return strconv.FormatInt(n, 10) }
	w := csv.NewWriter(c.Writer)
	_ = w.Write([]string{"Name", "Group", "Invited", "Answer", "People", "Wish", "Table", "Ceremonies", "Arrived", "Gift USD", "Gift KHR", "Gift note", "Link"})
	for _, g := range guests {
		_ = w.Write([]string{kit.Cell(g.Name), kit.Cell(g.Team), number(g.Seats), g.Answer, number(g.People), kit.Cell(g.Wish), number(g.Desk), kit.Cell(strings.ReplaceAll(g.Parts, "\n", ", ")), number(g.Arrived),
			fmt.Sprintf("%d.%02d", g.GiftUSD/100, g.GiftUSD%100), number(g.GiftKHR), kit.Cell(g.GiftNote), m.config.GuestURL + g.Code})
	}
	w.Flush()
}

// handleOpenEvent [Route]: GET /api/invites/e/:id
func (m *Module) handleOpenEvent(c *gin.Context) {
	v, err := m.OpenEvent(c.Request.Context(), c.Param("id"))
	m.answer(c, v, err)
}

// handleOpen [Route]: GET /api/invites/i/:code
func (m *Module) handleOpen(c *gin.Context) {
	v, err := m.Open(c.Request.Context(), c.Param("code"))
	m.answer(c, v, err)
}

// handleAnswer [Route]: POST /api/invites/i/:code/answer
func (m *Module) handleAnswer(c *gin.Context) {
	var in struct {
		Answer, Wish string
		People       int64
	}
	if body(c, &in) {
		m.answer(c, nil, m.Answer(c.Request.Context(), c.Param("code"), in.Answer, in.People, in.Wish))
	}
}

// handleSeen [Route]: POST /api/invites/i/:code/seen
func (m *Module) handleSeen(c *gin.Context) {
	m.answer(c, nil, m.Seen(c.Request.Context(), c.Param("code")))
}

// handleCalendar [Route]: GET /api/invites/i/:code/event.ics
func (m *Module) handleCalendar(c *gin.Context) {
	v, err := m.Open(c.Request.Context(), c.Param("code"))
	if err != nil {
		m.answer(c, nil, err)
		return
	}
	e := v.Event
	start, err := time.Parse(time.DateOnly+" 15:04", e.Day+" "+e.Clock)
	if e.Clock == "" {
		start, err = time.Parse(time.DateOnly, e.Day)
	}
	if err != nil {
		m.answer(c, nil, err)
		return
	}
	either := func(text, km string) string {
		if text == "" {
			return km
		}
		return text
	}
	at := kit.Event{ID: v.Guest.Code + "@invite-engine", Title: strings.TrimPrefix(e.Kind+": "+either(e.Names, e.NamesKm), ": "), Place: either(e.Place, e.PlaceKm), URL: m.config.GuestURL + v.Guest.Code, Start: start, AllDay: e.Clock == ""}
	c.Header("Content-Disposition", `attachment; filename="event.ics"`)
	c.Header("Cache-Control", "no-store")
	c.Data(http.StatusOK, "text/calendar; charset=utf-8", kit.Calendar(at))
}

// handleQR [Route]: GET /api/invites/i/:code/qr.png
func (m *Module) handleQR(c *gin.Context) {
	g, _, err := m.Guest(c.Request.Context(), c.Param("code"))
	if err != nil {
		m.answer(c, nil, err)
		return
	}
	code, err := qr.Encode(m.config.GuestURL+url.PathEscape(g.Code), qr.M)
	if err != nil {
		m.answer(c, nil, err)
		return
	}
	c.Header("Cache-Control", "private, max-age=86400")
	c.Data(http.StatusOK, "image/png", code.PNG())
}

// atDoor [Private]: returns the event of an entrance link, or answers 404.
func (m *Module) atDoor(c *gin.Context) (Event, bool) {
	e, err := m.Door(c.Request.Context(), c.Param("door"))
	if err != nil {
		m.answer(c, nil, err)
	}
	return e, err == nil
}

// handleDoor [Route]: GET /api/invites/door/:door?q=
func (m *Module) handleDoor(c *gin.Context) {
	e, ok := m.atDoor(c)
	if !ok {
		return
	}
	guests, err := m.Guests(c.Request.Context(), e.ID)
	q, found := strings.ToLower(strings.TrimSpace(c.Query("q"))), []Guest{}
	for _, g := range guests {
		if q != "" && strings.Contains(strings.ToLower(g.Name+" "+g.Team), q) && len(found) < 50 {
			found = append(found, g)
		}
	}
	m.answer(c, gin.H{"names": e.Names, "names_km": e.NamesKm, "day": e.Day, "arrived": Count(guests).Arrived, "guests": found}, err)
}

// handleWalkIn [Route]: POST /api/invites/door/:door/guests
func (m *Module) handleWalkIn(c *gin.Context) {
	e, ok := m.atDoor(c)
	var in struct {
		Name  string
		Seats int64
	}
	if ok && body(c, &in) {
		guests, err := m.Invite(c.Request.Context(), e.ID, []Guest{{Name: in.Name, Team: "At the door", Seats: in.Seats}})
		if err != nil {
			m.answer(c, nil, err)
			return
		}
		m.answer(c, guests[0], nil)
	}
}

// handleDoorGuest [Route]: GET /api/invites/door/:door/guests/:code
func (m *Module) handleDoorGuest(c *gin.Context) {
	e, ok := m.atDoor(c)
	if !ok {
		return
	}
	g, _, err := m.Guest(c.Request.Context(), c.Param("code"))
	if err == nil && g.EventID != e.ID {
		err = ErrNotFound
	}
	m.answer(c, g, err)
}

// handleArrive [Route]: PUT /api/invites/door/:door/guests/:code
func (m *Module) handleArrive(c *gin.Context) {
	e, ok := m.atDoor(c)
	var in Guest
	if ok && body(c, &in) {
		g, err := m.Arrive(c.Request.Context(), e.ID, c.Param("code"), in.ArrivedAt, in)
		m.answer(c, g, err)
	}
}
