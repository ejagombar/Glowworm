package server

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// Only widgets the dashboard can re-run can be pinned: a chart without its
// saved query would freeze at the moment it was pinned and quietly drift
// from the data.
func TestPinRequiresASavedQuery(t *testing.T) {
	h := newTestApp(t)
	c := &testClient{t: t, h: h, cookies: map[string]*http.Cookie{}}
	c.login("longpassword1")
	pin := func(body string) int {
		t.Helper()
		return c.do("POST", "/api/v1/widgets/pinned", "application/json", body).Code
	}
	snapshot := `{"title":"Spend","type":"bar","data":{"labels":["2026-01"],"series":[{"name":"Spend","values":[100]}]}}`
	if rec := c.do("POST", "/api/v1/widgets/pinned", "application/json", snapshot); rec.Code != 400 || !strings.Contains(rec.Body.String(), "no saved query") {
		t.Errorf("pinning a chart with no query: %d %s", rec.Code, rec.Body)
	}
	live := `{"title":"Spend","type":"bar","data":{},"plan":{"v":1,"sql":"SELECT 'a' AS label, 1 AS n"}}`
	if code := pin(live); code != 200 {
		t.Errorf("pinning a chart with a saved query: %d", code)
	}
	if code := pin(`{"title":"Note","type":"text","data":{"body":"Hi"}}`); code != 200 {
		t.Errorf("pinning text: %d", code)
	}
}

// The widget settings change a pinned widget's projection: the preview
// runs the saved query with it, and saving keeps it, so the dashboard
// draws it from then on.
func TestWidgetProjectionPreviewAndSave(t *testing.T) {
	h := newTestApp(t)
	c := &testClient{t: t, h: h, cookies: map[string]*http.Cookie{}}
	c.login("longpassword1")
	const sql = `SELECT '2024-01' AS m, 100 AS v UNION ALL SELECT '2024-02', 200`
	rec := c.do("POST", "/api/v1/widgets/pinned", "application/json",
		`{"title":"Savings","type":"line","data":{},"plan":{"v":1,"sql":"`+sql+`","columns":{"v":"money"}}}`)
	if rec.Code != 200 {
		t.Fatalf("pin: %d %s", rec.Code, rec.Body)
	}
	id := strings.Split(strings.Split(rec.Body.String(), `"id":"`)[1], `"`)[0]
	plan := `{"v":1,"sql":"` + sql + `","columns":{"v":"money"},"project":{"method":"trend","until":"+2m"}}`

	rec = c.do("POST", "/api/v1/widgets/preview", "application/json", `{"type":"line","plan":`+plan+`}`)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"2024-04"`) || !strings.Contains(rec.Body.String(), `"projected":true`) {
		t.Fatalf("preview: %d %s", rec.Code, rec.Body)
	}
	rec = c.do("POST", "/api/v1/widgets/preview", "application/json",
		`{"type":"line","plan":{"v":1,"sql":"SELECT 'Food' AS c, 1 AS v","columns":{"v":"money"},"project":{}}}`)
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), "needs dates") {
		t.Errorf("preview of a series without dates: %d %s", rec.Code, rec.Body)
	}

	if rec = c.do("PATCH", "/api/v1/widgets/pinned/"+id, "application/json", `{"plan":`+plan+`}`); rec.Code != 200 {
		t.Fatalf("save: %d %s", rec.Code, rec.Body)
	}
	if rec = c.do("PATCH", "/api/v1/widgets/pinned/"+id, "application/json", `{"plan":{"sql":"nope"}}`); rec.Code != 400 {
		t.Errorf("saving a broken plan: %d", rec.Code)
	}
	rec = c.do("GET", "/api/v1/widgets/pinned", "", "")
	if !strings.Contains(rec.Body.String(), `2024-04`) || !strings.Contains(rec.Body.String(), `projected`) {
		t.Fatalf("dashboard doesn't draw the saved projection: %s", rec.Body)
	}
}

// Section titles and dividers split the dashboard into parts, each its
// own grid. Each one added is a new one, and a title can be renamed.
func TestDashboardSections(t *testing.T) {
	h := newTestApp(t)
	c := &testClient{t: t, h: h, cookies: map[string]*http.Cookie{}}
	c.login("longpassword1")
	pin := func(body string) string {
		t.Helper()
		rec := c.do("POST", "/api/v1/widgets/pinned", "application/json", body)
		if rec.Code != 200 {
			t.Fatalf("pin %s: %d %s", body, rec.Code, rec.Body)
		}
		return strings.Split(strings.Split(rec.Body.String(), `"id":"`)[1], `"`)[0]
	}
	// Clear the example widgets a new dashboard starts with.
	if rec := c.do("GET", "/api/v1/widgets/pinned", "", ""); rec.Code == 200 {
		for _, part := range strings.Split(rec.Body.String(), `"id":"`)[1:] {
			c.do("DELETE", "/api/v1/widgets/pinned/"+strings.Split(part, `"`)[0], "", "")
		}
	}
	a := pin(`{"title":"Note A","type":"text","data":{"body":"A"}}`)
	sec := pin(`{"title":"New section","type":"section","data":{}}`)
	d1 := pin(`{"title":"Divider","type":"divider","data":{}}`)
	d2 := pin(`{"title":"Divider","type":"divider","data":{}}`)
	b := pin(`{"title":"Note B","type":"text","data":{"body":"B"}}`)
	if d1 == d2 {
		t.Fatal("a second divider reused the first")
	}
	order := `{"items":[{"id":"` + sec + `","position":0,"col":12,"rows":1},{"id":"` + a + `","position":1,"col":4,"rows":2},` +
		`{"id":"` + d1 + `","position":2,"col":12,"rows":1},{"id":"` + b + `","position":3,"col":4,"rows":2}]}`
	if rec := c.do("PUT", "/api/v1/widgets/pinned", "application/json", order); rec.Code != 200 {
		t.Fatalf("reorder: %d %s", rec.Code, rec.Body)
	}
	c.do("DELETE", "/api/v1/widgets/pinned/"+d2, "", "")
	if rec := c.do("PATCH", "/api/v1/widgets/pinned/"+sec, "application/json", `{"title":"Savings","type":"section","data":{}}`); rec.Code != 200 {
		t.Fatalf("rename: %d %s", rec.Code, rec.Body)
	}
	page := c.do("GET", "/", "", "").Body.String()
	board := page[strings.Index(page, `id="pinnedGrid"`):]
	at := func(s string) int {
		t.Helper()
		i := strings.Index(board, s)
		if i < 0 {
			t.Fatalf("no %s on the dashboard", s)
		}
		return i
	}
	title, gridA, noteA, rule, gridB, noteB := at(`<h2 class="widget-title">Savings</h2>`), at(`class="widgets-grid"`), at(`Note A`),
		at(`layout-divider`), strings.LastIndex(board, `class="widgets-grid"`), at(`Note B`)
	inOrder := title < gridA && gridA < noteA && noteA < rule && rule < gridB && gridB < noteB
	if !inOrder || gridA == gridB {
		t.Errorf("parts out of order: title %d, grid %d, A %d, divider %d, grid %d, B %d", title, gridA, noteA, rule, gridB, noteB)
	}
	at(`--heading-size: 17px; --rule-weight: 1px`)
	at(`<hr />`)
	body := `{"title":"Accounts","type":"section","data":{"show_line":true,"weight":4,"font_size":24}}`
	if rec := c.do("PATCH", "/api/v1/widgets/pinned/"+d1, "application/json", body); rec.Code != 200 {
		t.Fatalf("style divider: %d %s", rec.Code, rec.Body)
	}
	page = c.do("GET", "/", "", "").Body.String()
	board = page[strings.Index(page, `id="pinnedGrid"`):]
	at(`--heading-size: 24px; --rule-weight: 4px`)
	at(`<h2 class="widget-title">Accounts</h2><hr />`)
}

// A table's columns of figures are right-aligned, not just its last.
func TestTableNumericColumns(t *testing.T) {
	got := tableNumericColumns(4, [][]string{{"Tesco", "£1,234.00", "weekly", "12"}, {"Aldi", "−£5.00", "", "3%"}})
	if want := []bool{false, true, false, true}; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("got %v, want %v", got, want)
	}
}
