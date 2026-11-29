package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"time"

	"github.com/rojoloco04/draftsmith/internal/appwin"
	"github.com/rojoloco04/draftsmith/internal/web"
)

// takeOver deals with a copy of Draftsmith already serving addr, before
// this one touches the archive or index. The same build shows its window
// and this start ends there (done). Any other build is asked to quit (one
// too old to be asked is ended), and this one starts in its place: a
// newer exe never opens a window onto an older server.
func takeOver(addr string, logger *log.Logger) (done bool, err error) {
	if !isDraftsmith(addr) {
		return false, nil
	}
	mine := versionLine()
	info, infoErr := appInfo(addr)
	if infoErr == nil && info.Build == mine {
		if info.Window {
			appwin.AllowForeground()
			if appPost(addr, "show") == nil {
				logger.Printf("already running: showed its window")
				return true, nil
			}
		}
		return false, nil // no window there: serve opens one onto it
	}
	other := info.Build
	if infoErr != nil {
		other = "an older build"
	}
	logger.Printf("replacing the running Draftsmith (%s) with %s", other, mine)
	if appPost(addr, "quit") != nil {
		if err := endOldCopy(addr); err != nil {
			return true, fmt.Errorf("an older Draftsmith is still running and couldn't be closed (%v); end draftsmith.exe in Task Manager and start it again", err)
		}
	}
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
		if ln, err := net.Listen("tcp", addr); err == nil {
			ln.Close()
			return false, nil
		}
	}
	return true, errors.New("the running Draftsmith didn't close; end draftsmith.exe in Task Manager and start it again")
}

type runningApp struct {
	Build  string `json:"build"`
	Window bool   `json:"window"`
}

func appInfo(addr string) (runningApp, error) {
	var out runningApp
	req, _ := http.NewRequest(http.MethodGet, "http://"+addr+"/app/info", nil)
	req.Header.Set(web.AppHeader, "app")
	c := http.Client{Timeout: 2 * time.Second}
	resp, err := c.Do(req)
	if err != nil {
		return out, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return out, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return out, json.NewDecoder(resp.Body).Decode(&out)
}

func appPost(addr, action string) error {
	req, _ := http.NewRequest(http.MethodPost, "http://"+addr+"/app/"+action, nil)
	req.Header.Set(web.AppHeader, "app")
	c := http.Client{Timeout: 2 * time.Second}
	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return nil
}
