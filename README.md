# invite-engine: Backend for online invitations

**[Example](https://sornisith.github.io/example/invite-engine)**

Events with a guest list, a personal link for each guest, answers, ceremonies, tables and an entrance with gifts. Only a JSON API, no pages: put any web or phone app in front of it.

## Configuration

```go
invites := inviteengine.New(inviteengine.Config{Router: r, Auth: auth, DB: db.DB, Dialect: string(db.Dialect), GuestURL: "https://example.com/i/"})
err := invites.Init()
```

### Config

| Field | Type | Default |
| --- | --- | --- |
| `DB` | `*sql.DB` | required |
| `Router` | `gin.IRouter` | none = no routes |
| `Auth` | `authapi.Authenticator` | required with `Router` |
| `GuestURL` | `string` | required with `Router`; your page for guests, the code comes behind it |
| `Dialect` | `string` | `"sqlite"`, `"postgres"`, `"mysql"` |
| `TablePrefix` | `string` | `"nz_invite_"` |
| `Prefix` | `string` | `"/api/invites"` |
| `FreePeople` | `int64` | `0` = no limit; `5` = people on all normal invitations of one user |
| `MaxGuests` / `MaxEvents` | `int` | `2000` for each invitation / `20` for each user |
| `Check` | `func(e *Event) error` | none; the error is shown to the host |
| `MayEdit` | `func(user authapi.User, e Event) bool` | none = only the host |
| `OnAnswer` | `func(ctx, e Event, g Guest)` | none; send an email or a Telegram message |
| `Limit` | `gin.HandlerFunc` | `guardapi.Limit(60, 60)`, guests and entrance |
| `Logger` | `*slog.Logger` | `slog.Default()` |

## Custom

```go
inviteengine.Config{
	FreePeople: 5,
	MayEdit:    func(u authapi.User, e inviteengine.Event) bool { return e.Premium && perms.Can(u.ID, "invites", "manage") },
	OnAnswer: func(ctx context.Context, e inviteengine.Event, g inviteengine.Guest) {
		_ = notify.Send(ctx, "user:"+e.UserID, notifyapi.Note{Title: g.Name + ": " + g.Answer})
	},
}

jobs.Every("invites", time.Hour, invites.Run)   // deletes invitations after EndsAt
err := invites.SetPremium(ctx, eventID, true)   // after a payment
authapi.Config{OnDelete: func(ctx context.Context, u authapi.User) error { return invites.DeleteUser(ctx, u.ID) }}
```

```js
// new invitation; "data" is free for your pages: design, colors, photos
const e = await post("/api/invites/events", {kind: "Wedding", names: "Dara & Sophea", names_km: "តារា និង សុភា", day: "2027-01-30", clock: "17:00",
  place: "Garden Hall", program: "# Morning | ពេលព្រឹក | Home\n07:30 | Procession\n# Evening | ពេលល្ងាច\n17:00 | Dinner", data: JSON.stringify({design: "silk"})})
// guests: the link is GuestURL + code
const guests = await post(`/api/invites/events/${e.id}/guests`, {guests: [{name: "Aunt Bopha", team: "Family", seats: 4}, {name: "Visal", parts: "Evening"}]})
// page of a guest
const {event, program, guest, wishes} = await get("/api/invites/i/" + code)
await post(`/api/invites/i/${code}/answer`, {answer: "yes", people: 3, wish: "Be happy"})
```

## API

- `inviteengine.New(config Config) *Module`, `(m *Module) Init() error`, `Run(ctx) error`
- `Create(ctx, Event) (Event, error)`, `Event(ctx, id)`, `Events(ctx, userID)`, `Change(ctx, id, func(e *Event) error)`, `Delete(ctx, id)`, `DeleteUser(ctx, userID)`
- `SetPremium(ctx, id, on)`, `NewDoor(ctx, id) (string, error)`
- `Invite(ctx, eventID, []Guest) ([]Guest, error)`, `Guests(ctx, eventID)`, `Guest(ctx, code) (Guest, Event, error)`, `ChangeGuest(ctx, eventID, code, func(g *Guest) error)`, `RemoveGuest(ctx, eventID, code)`
- `Open(ctx, code) (Invitation, error)`, `OpenEvent(ctx, id)`, `Answer(ctx, code, answer, people, wish)`, `Seen(ctx, code)`
- `Door(ctx, door) (Event, error)`, `Arrive(ctx, eventID, code, seen, Guest)`, `FillDesks(ctx, eventID)`, `ClearDesks(ctx, eventID)`
- `inviteengine.Lines(program) []Line`, `Parts(program) []string`, `Only(event, parts) Event`, `Count(guests) Totals`
- For an own table of guests: `Ceremonies(program) (before []string, parts []Ceremony)`, `MoveParts(chosen, old, now) (string, bool)`, `inviteengine.FillDesks(guests, size)`, `guest.Coming() int64`

## Endpoints

| Method | Path | Returns |
| --- | --- | --- |
| `GET` `POST` | `/api/invites/events` | own invitations / new one |
| `GET` `PUT` `DELETE` | `/api/invites/events/:id` | invitation; `PUT` changes only the fields it gets: `{"hidden": true}` |
| `GET` `POST` | `/api/invites/events/:id/guests` | guests and totals / `{"guests": [{"name": "", "team": "", "seats": 2, "parts": ""}]}`; `402` over `FreePeople` |
| `PUT` `DELETE` | `/api/invites/events/:id/guests/:code` `{"name": "", "seats": 2, "desk": 1, "sent": true, "closed": true, "hidden": true}` | guest |
| `POST` | `/api/invites/events/:id/desks` `{"do": "fill"}` or `"clear"` | guests with tables |
| `POST` | `/api/invites/events/:id/door` | new secret for the entrance, the old one stops |
| `GET` | `/api/invites/events/:id/guests.csv` | table for Excel |
| `GET` | `/api/invites/i/:code` | what this guest may see; `410` closed |
| `POST` | `/api/invites/i/:code/answer` `{"answer": "yes", "people": 2, "wish": ""}` | `204` |
| `POST` | `/api/invites/i/:code/seen` | `204`, call it when the guest opens the envelope |
| `GET` | `/api/invites/i/:code/event.ics` `/qr.png` | calendar file, QR of the personal link |
| `GET` | `/api/invites/e/:id` | invitation without a guest; `403` when it is not premium and `FreePeople` is set |
| `GET` | `/api/invites/door/:door?q=` | search at the entrance |
| `POST` | `/api/invites/door/:door/guests` `{"name": "", "seats": 1}` | guest without an invitation |
| `GET` `PUT` | `/api/invites/door/:door/guests/:code` `{"arrived": 2, "gift_usd": 5000, "gift_khr": 0, "gift_note": "", "arrived_at": 0}` | guest; send the `arrived_at` you have read, `409` another phone was faster |

## Program

| Line | Meaning |
| --- | --- |
| `# Evening \| ពេលល្ងាច \| Garden Hall \| 2027-01-30` | ceremony: name, Khmer name, place, day |
| `17:00 \| Dinner \| ពិសាភោជនាហារ` | time, text, Khmer text |

- `parts` of a guest: names of ceremonies, one in each line, empty = all. The guest gets only these, with their time and place.
- A ceremony with a new name keeps its guests. One that guests need cannot be deleted.

## Limits

- No pages, card designer, Excel import, payment or reminders: see `invite-app`, `card-design-api`, `import-api`, `khqr-api`, `notify-api`.
- `data` goes to every guest of the invitation: no secrets in it.
- Who has the link of a guest can answer for this guest.
- Deleting a guest gives the place back; add a rate limit before a big public start.
- Gifts are written down, not checked.
