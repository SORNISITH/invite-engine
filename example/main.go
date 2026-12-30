// Demo of invite-engine: go run ./example, then open http://127.0.0.1:8124
package main

import (
	"context"
	"database/sql"
	_ "embed"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"time"

	authapi "github.com/SORNISITH/auth-api"
	inviteengine "github.com/SORNISITH/invite-engine"
	themeui "github.com/SORNISITH/theme-ui"
	"github.com/gin-gonic/gin"
	_ "modernc.org/sqlite"
)

//go:embed index.html
var pageText string

var page = template.Must(template.New("page").Parse(pageText))

// demoAuth [Private]: everyone is the user "demo", never use it in a real app.
type demoAuth struct{}

// CurrentUser [Private]: the demo user.
func (demoAuth) CurrentUser(*gin.Context) (authapi.User, bool) {
	return authapi.User{ID: "demo", Email: "demo@example.com", Username: "demo"}, true
}

// InjectUser [Private]: does nothing.
func (demoAuth) InjectUser() gin.HandlerFunc { return func(*gin.Context) {} }

// RequireAuth [Private]: lets everyone pass.
func (demoAuth) RequireAuth() gin.HandlerFunc { return func(*gin.Context) {} }

// check [Private]: stops the demo on a setup error.
func check(err error) {
	if err != nil {
		log.Fatal(err)
	}
}

func main() {
	db, err := sql.Open("sqlite", ":memory:")
	check(err)
	db.SetMaxOpenConns(1)
	r := gin.New()
	check(themeui.New(themeui.Config{Router: r, Pick: func(c *gin.Context) themeui.Theme {
		name, _ := c.Cookie("theme")
		theme, _ := themeui.Find(name)
		return theme
	}}).Init())
	invites := inviteengine.New(inviteengine.Config{
		Router: r, Auth: demoAuth{}, DB: db, Dialect: "sqlite",
		GuestURL: "http://127.0.0.1:8124/api/invites/i/",
	})
	check(invites.Init())
	ctx := context.Background()
	day := time.Now().UTC().AddDate(0, 1, 0).Format(time.DateOnly)
	event, err := invites.Create(ctx, inviteengine.Event{
		UserID: "demo", Kind: "Wedding", Names: "Dara & Sophea", Day: day, Clock: "17:00", Place: "Garden Hall",
		Program: fmt.Sprintf("# Evening | ពេលល្ងាច | Garden Hall | %s\n17:00 | Dinner | ពិសាភោជនាហារ", day),
		Data:    `{"design":"silk"}`,
	})
	check(err)
	guests, err := invites.Invite(ctx, event.ID, []inviteengine.Guest{
		{Name: "Aunt Bopha", Team: "Family", Seats: 4},
		{Name: "Visal", Team: "Friends", Seats: 1},
	})
	check(err)
	r.GET("/", func(c *gin.Context) {
		if name, set := c.GetQuery("theme"); set {
			if theme, ok := themeui.Find(name); ok {
				c.SetCookie("theme", theme.Name, 0, "/", "", false, true)
			} else {
				c.SetCookie("theme", "", -1, "/", "", false, true)
			}
			c.Redirect(http.StatusSeeOther, "/")
			return
		}
		name, _ := c.Cookie("theme")
		theme, _ := themeui.Find(name)
		c.Header("Content-Type", "text/html; charset=utf-8")
		if err := page.Execute(c.Writer, gin.H{"Themes": themeui.Themes, "Theme": theme, "EventID": event.ID, "GuestCode": guests[0].Code, "GuestSeats": guests[0].Seats}); err != nil {
			log.Print(err)
		}
	})
	check(r.Run("127.0.0.1:8124"))
}
