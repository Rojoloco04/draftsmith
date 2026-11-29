package web

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"
)

func TestAppControl(t *testing.T) {
	srv, ts := newTestApp(t, nil)
	shown, quit := make(chan bool, 1), make(chan bool, 1)
	srv.SetAppControl(AppControl{Build: "draftsmith 9.9.9", Show: func() { shown <- true }, Quit: func() { quit <- true }})

	do := func(method, path string, header bool) *http.Response {
		req, _ := http.NewRequest(method, ts.URL+path, nil)
		if header {
			req.Header.Set(AppHeader, "app")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	// Without the header (any web page could send that), nothing happens.
	for _, c := range []struct{ method, path string }{{"GET", "/app/info"}, {"POST", "/app/quit"}, {"POST", "/app/show"}} {
		if resp := do(c.method, c.path, false); resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s %s without the header: %d", c.method, c.path, resp.StatusCode)
		}
	}
	resp := do("GET", "/app/info", true)
	var info struct {
		Build  string `json:"build"`
		Window bool   `json:"window"`
	}
	json.NewDecoder(resp.Body).Decode(&info)
	resp.Body.Close()
	if info.Build != "draftsmith 9.9.9" || !info.Window {
		t.Errorf("info %+v", info)
	}
	if resp := do("POST", "/app/show", true); resp.StatusCode != http.StatusNoContent {
		t.Errorf("show: %d", resp.StatusCode)
	}
	if resp := do("POST", "/app/quit", true); resp.StatusCode != http.StatusNoContent {
		t.Errorf("quit: %d", resp.StatusCode)
	}
	for _, ch := range []chan bool{shown, quit} {
		select {
		case <-ch:
		case <-time.After(2 * time.Second):
			t.Error("an action didn't run")
		}
	}
	if resp := do("POST", "/app/reboot", true); resp.StatusCode != http.StatusNotFound {
		t.Errorf("unknown action: %d", resp.StatusCode)
	}
}
