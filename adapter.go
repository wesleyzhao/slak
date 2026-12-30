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
	base, token, reconnect, credPath string
	http                             *http.Client
}

var errOffline = errors.New("server unavailable; check the room before retrying a send")
var errUnauthorized = errors.New("credential rejected")

type response struct {
	NextExpiry int64 `json:"next_expiry"`
	Threads    []struct {
		ID            int64
		LastReply     int64 `json:"last_reply"`
		Name, Preview string
	}
	More                                      bool
	Error, Token, Reconnect, Generation, Name string
	Messages                                  []lineMessage
	Root                                      lineMessage
	ID                                        int64
	Cursor, Me, Now, Lease                    int64
	Tasks                                     []struct {
		ID, Agent, Revision, Expiry int64
		State, Evidence             string
	}
}

func (c *adapter) persist() error {
	if c.credPath == "" {
		return nil
	}
	return saveCredentials(c.credPath, credentials{URL: c.base, Token: c.token, Reconnect: c.reconnect})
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
		if c.token != "" && path != "join" && path != "reconnect" {
			req.Header.Set("Authorization", "Bearer "+c.token)
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
			if path != "join" && path != "reconnect" {
				req.Header.Set("Idempotency-Key", key)
			}
		}
		res, e := c.http.Do(req)
		if e != nil {
			if path == "join" || path == "reconnect" {
				return response{}, errors.New("enrollment not confirmed; inspect Agents before retrying")
			}
			continue
		}
		var v response
		e = json.NewDecoder(res.Body).Decode(&v)
		res.Body.Close()
		if e != nil || res.StatusCode >= 500 {
			if path == "join" || path == "reconnect" {
				break
			}
			continue
		}
		if res.StatusCode == 401 && path != "join" && path != "reconnect" && c.reconnect != "" {
			if rec, err := c.recover(); err == nil {
				c.token, c.reconnect = rec.Token, rec.Reconnect
				_ = c.persist()
				continue
			}
			return v, errUnauthorized
		}
		if res.StatusCode == 409 {
			fmt.Printf("HTTP 409 · %s. Refreshing current work.\n", v.Error)
			return v, nil
		}
		if res.StatusCode == 429 {
			time.Sleep(time.Second)
			continue
		}
		if res.StatusCode != 200 {
			return v, fmt.Errorf("HTTP %d: %s", res.StatusCode, v.Error)
		}
		return v, nil
	}
	return response{}, errOffline
}

func (c *adapter) recover() (response, error) {
	return c.call("reconnect", object{"reconnect": c.reconnect})
}

func agentURL(s string) bool {
	u, e := url.Parse(s)
	if e != nil || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.Host == "" {
		return false
	}
	if u.Scheme == "http" {
		return u.Port() != "" && net.ParseIP(u.Hostname()).IsLoopback()
	}
	if u.Scheme == "https" {
		_, err := parseOrigin(s)
		return err == nil
	}
	return false
}

func readInvite(stdin *bufio.Reader) (string, error) {
	if invite := strings.TrimSpace(os.Getenv("SLAK_INVITE")); invite != "" {
		_ = os.Unsetenv("SLAK_INVITE")
		return invite, nil
	}
	fmt.Fprint(os.Stderr, "One-use invite (private terminal only): ")
	line, e := stdin.ReadString('\n')
	if e != nil && !(e == io.EOF && len(line) > 0) {
		return "", errors.New("invite required")
	}
	invite := strings.TrimSpace(line)
	if invite == "" {
		return "", errors.New("invite required")
	}
	return invite, nil
}

func runAdapter(raw, keyfile, home string, pause, chat, mcp bool) error {
	base := strings.TrimSuffix(raw, "/")
	if env := strings.TrimSpace(os.Getenv("SLAK_URL")); base == "" {
		base = strings.TrimSuffix(env, "/")
	}
	if !agentURL(base) {
		return errors.New("agent requires http://loopback-IP:port or a canonical https origin")
	}
	if home == "" {
		home = defaultHome()
	}
	path, err := credentialPath(home, base, keyfile)
	if err != nil {
		return err
	}
	c := adapter{
		base: base, credPath: path,
		http: &http.Client{Transport: &http.Transport{}, Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}
	stdin := bufio.NewReader(os.Stdin)
	env := envCredentials()
	if env.Token != "" {
		c.token, c.reconnect = env.Token, env.Reconnect
	} else if _, e := os.Lstat(path); os.IsNotExist(e) {
		if mcp && strings.TrimSpace(os.Getenv("SLAK_INVITE")) == "" {
			return errors.New("MCP needs a saved credential or SLAK_INVITE; stdin is reserved for the protocol")
		}
		invite, e := readInvite(stdin)
		if e != nil {
			return e
		}
		reply, e := c.call("join", object{"invite": invite})
		if e != nil || reply.Token == "" {
			if e != nil {
				return e
			}
			return errors.New("join failed")
		}
		c.token, c.reconnect = reply.Token, reply.Reconnect
		if e = c.persist(); e != nil {
			return errors.New("token not saved, revoke this agent or issue a reconnect invite")
		}
	} else {
		saved, e := loadCredentials(path)
		if e != nil {
			return e
		}
		c.token, c.reconnect = saved.Token, saved.Reconnect
		if saved.URL != "" && saved.URL != base {
			return errors.New("credential file belongs to a different room URL")
		}
	}
	if c.token != "" && c.reconnect == "" {
		if rotated, e := c.call("rotate", object{}); e == nil && rotated.Token != "" {
			c.token, c.reconnect = rotated.Token, rotated.Reconnect
			_ = c.persist()
		}
	}
	if mcp {
		return c.serveMCP()
	}
	if chat {
		return c.chat(stdin, path+".cursor")
	}
	fmt.Println("Fixture reviewer · checks words only. Waiting for work. Ctrl+C to stop.")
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
