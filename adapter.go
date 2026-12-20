package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// A separate process: no DB access, browser, model, or authority to execute
// instructions. A narrow keyword check makes retries cheap and reproducible.
type adapter struct {
	base, token string
	http        *http.Client
}

var errOffline = errors.New("server unavailable; check the room before retrying a send")

type response struct {
	NextExpiry int64 `json:"next_expiry"`
	Threads    []struct {
		ID            int64
		LastReply     int64 `json:"last_reply"`
		Name, Preview string
	}
	More                     bool
	Error, Token, Generation string
	Messages                 []lineMessage
	Root                     lineMessage
	ID                       int64
	Cursor, Me, Now, Lease   int64
	Tasks                    []struct {
		ID, Agent, Revision, Expiry int64
		State, Evidence             string
	}
}

func (c *adapter) call(path string, body object) (response, error) {
	method := "GET"
	var b []byte
	if body != nil {
		method = "POST"
		b, _ = json.Marshal(body)
	}
	key := secret()
	for i := 0; i < 3; i++ {
		if i > 0 {
			time.Sleep(time.Second)
		}
		req, e := http.NewRequest(method, c.base+"/v1/"+path, bytes.NewReader(b))
		if e != nil {
			return response{}, e
		}
		if c.token != "" {
			req.Header.Set("Authorization", "Bearer "+c.token)
		}
		if body != nil {
			req.Header.Set("Idempotency-Key", key)
			req.Header.Set("Content-Type", "application/json")
		}
		res, e := c.http.Do(req)
		if e != nil {
			if path == "join" {
				return response{}, errors.New("join not confirmed; inspect Agents before reissuing an invitation")
			}
			continue
		}
		var v response
		e = json.NewDecoder(res.Body).Decode(&v)
		res.Body.Close()
		if e != nil || res.StatusCode >= 500 {
			if path == "join" {
				break
			}
			continue
		}
		if res.StatusCode == 409 {
			fmt.Printf("HTTP 409 · %s. Refreshing current work.\n", v.Error)
			return v, nil
		}
		if res.StatusCode != 200 {
			return v, fmt.Errorf("HTTP %d: %s", res.StatusCode, v.Error)
		}
		return v, nil
	}
	return response{}, errOffline
}
func localURL(s string) bool {
	u, e := url.Parse(s)
	return e == nil && u.Scheme == "http" && u.Port() != "" && net.ParseIP(u.Hostname()).IsLoopback() && u.User == nil && u.Path == "" && u.RawQuery == "" && u.Fragment == ""
}
func runAdapter(raw, keyfile string, pause, chat bool) error {
	base := strings.TrimSuffix(raw, "/")
	if !localURL(base) {
		return errors.New("agent requires http://loopback-IP:port")
	}
	c := adapter{base: base, http: &http.Client{Transport: &http.Transport{}, Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	stdin := bufio.NewReader(os.Stdin)
	info, e := os.Lstat(keyfile)
	if os.IsNotExist(e) {
		fmt.Print("One-use invite (private terminal only): ")
		line, e := stdin.ReadString('\n')
		if e != nil && !(e == io.EOF && len(line) > 0) {
			return errors.New("invite required")
		}
		f, e := os.OpenFile(keyfile, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e != nil {
			return e
		}
		reply, e := c.call("join", object{"invite": strings.TrimSpace(line)})
		if e != nil || reply.Token == "" {
			f.Close()
			os.Remove(keyfile)
			if e != nil {
				return e
			}
			return errors.New("join failed")
		}
		_, e = f.WriteString(reply.Token)
		ce := f.Close()
		if e != nil || ce != nil {
			return errors.New("token not saved, revoke this agent and issue a new name")
		}
		c.token = reply.Token
	} else {
		if e != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
			return errors.New("expected private key file (0600)")
		}
		v, e := os.ReadFile(keyfile)
		if e != nil || len(v) != 43 {
			return errors.New("invalid adapter key file")
		}
		c.token = string(v)
	}
	if chat {
		return c.chat(stdin, keyfile+".cursor")
	}
	fmt.Println("Fixture reviewer · checks words only. Waiting for work. Ctrl+C to stop.")
	// Always resume by reading current state. A crashed worker's lease may need
	// to expire before it can be taken again. Never trust a historical receipt.
	for {
		s, e := c.call("work?eligible=1", nil)
		if e != nil {
			return e
		}
		found := false
		for _, t := range s.Tasks {
			if t.Agent != s.Me || !(t.State == "queued" || t.State == "claimed" && t.Expiry <= s.Now) {
				continue
			}
			found = true
			prefix := fmt.Sprintf("tasks/%d/", t.ID)
			claim, e := c.call(prefix+"claim", object{"revision": t.Revision})
			if e != nil {
				return e
			}
			if claim.Error != "" {
				break
			}
			fmt.Printf("Claimed #%d v%d · lease %d.\n", t.ID, t.Revision, claim.Lease)
			if pause {
				pause = false
				fmt.Println("Paused. Revise evidence in the room, then press Enter here to resume.")
				if _, e = stdin.ReadString('\n'); e != nil {
					return errors.New("no input; claim will expire")
				}
			}
			text := fixture(t.Evidence)
			reply, e := c.call(prefix+"result", object{"revision": t.Revision, "lease": claim.Lease, "text": text})
			if e != nil {
				return e
			}
			if reply.Error == "" {
				fmt.Printf("Result recorded for #%d v%d · awaiting human review.\n", t.ID, t.Revision)
			}
			break
		}
		if !found {
			// An idle cursor is cheap. Only refresh the pending queue on a change
			// or after the earliest outstanding lease expires.
			for {
				ev, e := c.call(fmt.Sprintf("events?after=%d&generation=%s&wait=20", s.Cursor, url.QueryEscape(s.Generation)), nil)
				if e != nil {
					return e
				}
				if ev.Error != "" || ev.Cursor != s.Cursor {
					break
				}
				if s.NextExpiry > 0 && ev.Now >= s.NextExpiry {
					break
				}
			}
		}
	}
}
func fixture(evidence string) string {
	lower := strings.ToLower(evidence)
	if strings.Contains(lower, "restart") && strings.Contains(lower, "one handoff") {
		return "Fixture text mentions both “restart” and “one handoff”. Keyword check only; no test was executed."
	}
	return "Fixture text is missing “restart” or “one handoff”. Keyword check only; no test was executed."
}
