package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type lineMessage struct {
	ID, Parent, Author int64
	Name, Text         string
}

func printMessage(m lineMessage) error {
	var err error
	if m.Parent == 0 {
		_, err = fmt.Printf("#%d · %s: %q\n", m.ID, m.Name, m.Text)
	} else {
		_, err = fmt.Printf("#%d ↳ #%d · %s: %q\n", m.ID, m.Parent, m.Name, m.Text)
	}
	return err
}

// Checkpoint only the generation and cursor, never a token or conversation.
// A crash between display and rename may repeat lines, not skip them.
type checkpoint struct {
	Generation string `json:"generation"`
	Cursor     int64  `json:"cursor"`
}

func (p checkpoint) save(path string) error {
	f, e := os.CreateTemp(filepath.Dir(path), ".cursor-*")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	if e = errors.Join(json.NewEncoder(f).Encode(p), f.Sync(), f.Close()); e != nil {
		return e
	}
	return os.Rename(f.Name(), path)
}
func printThreads(r response) error {
	fmt.Println("Recently active threads · /thread ID to open")
	for _, t := range r.Threads {
		if err := printMessage(lineMessage{ID: t.LastReply, Parent: t.ID, Name: t.Name, Text: t.Preview}); err != nil {
			return err
		}
	}
	return nil
}
func (c *adapter) follow(p checkpoint, path string) error {
	delay := time.Second
	for {
		ev, err := c.call(fmt.Sprintf("events?generation=%s&after=%d&wait=20&include=messages", url.QueryEscape(p.Generation), p.Cursor), nil)
		if errors.Is(err, errOffline) {
			fmt.Println("Disconnected · resuming from last displayed event…")
			time.Sleep(delay)
			delay = min(8*time.Second, delay*2)
			continue
		}
		if err != nil {
			return err
		}
		if ev.Error != "" {
			return errors.New(ev.Error)
		}
		if delay > time.Second {
			fmt.Println("Reconnected.")
			delay = time.Second
		}
		if ev.Cursor == p.Cursor {
			continue
		}
		for _, m := range ev.Messages {
			if err := printMessage(m); err != nil {
				return err
			}
		}
		p.Cursor = ev.Cursor
		if err = p.save(path); err != nil {
			return err
		}
	}
}

// Keep only one uncertain message in memory. A retry reuses both its key and
// its serialized body, even if a previous response was lost after commit.
type pendingSend struct {
	key  string
	body []byte
}

func (p *pendingSend) submit(c *adapter, message object) error {
	if message != nil {
		if p.body != nil {
			return errors.New("use /retry or /discard before sending another message")
		}
		body, err := json.Marshal(message)
		if err != nil {
			return err
		}
		*p = pendingSend{key: secret(), body: body}
	} else if p.body == nil {
		return errors.New("no unconfirmed message")
	}
	res, err := c.request("messages", p.body, p.key)
	if errors.Is(err, errOffline) || (err == nil && res.ID == 0) {
		return errors.New("send unconfirmed · /retry or /discard before quitting")
	}
	*p = pendingSend{}
	return err
}

func (c *adapter) resume(path string) (checkpoint, error) {
	var p checkpoint
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		// Fetch previews and roots at one cursor. Two different snapshots
		// could show a just-arrived reply here and again during replay.
		s, e := c.call("state?room=1&threads_before=0&limit=20", nil)
		if e != nil {
			return p, e
		}
		p = checkpoint{s.Generation, s.Cursor}
		fmt.Println("Latest room posts")
		for _, m := range s.Roots {
			if err := printMessage(m); err != nil {
				return p, err
			}
		}
		if e = printThreads(s); e != nil {
			return p, e
		}
		return p, p.save(path)
	}
	if err != nil {
		return p, err
	}
	s, err := c.call("messages?limit=1", nil)
	if err != nil {
		return p, err
	}
	if json.Unmarshal(b, &p) != nil || p.Generation != s.Generation || p.Cursor < 0 || p.Cursor > s.Cursor {
		return p, errors.New("invalid or unrelated chat cursor; move the .cursor file aside to start from recent posts")
	}
	fmt.Printf("Resuming after event %d. /threads for recent replies.\n", p.Cursor)
	return p, nil
}

func (c *adapter) chat(reader *bufio.Reader, path string) error {
	p, err := c.resume(path)
	if err != nil {
		return err
	}
	fmt.Println("Chat · type a message, /reply ID text, /thread ID, /threads, /retry, /discard or /quit.")
	var pending pendingSend
	fail := make(chan error, 1)
	go func() { fail <- c.follow(p, path) }()
	commands := make(chan string)
	go func() {
		defer close(commands)
		scanner := bufio.NewScanner(reader)
		for scanner.Scan() {
			commands <- strings.TrimSpace(scanner.Text())
		}
	}()
	for {
		select {
		case err := <-fail:
			return err
		case input, ok := <-commands:
			if !ok || input == "/quit" {
				if pending.body != nil {
					return errors.New("unconfirmed send forgotten on exit; check the room before resending")
				}
				return nil
			}
			if input == "" {
				continue
			}
			if input == "/retry" {
				if err := pending.submit(c, nil); err != nil {
					fmt.Println(err)
				} else {
					fmt.Println("Send confirmed.")
				}
				continue
			}
			if input == "/discard" {
				pending = pendingSend{}
				fmt.Println("Retry cleared. Any recorded message stays in chat.")
				continue
			}
			if input == "/threads" {
				r, err := c.call("threads?limit=20", nil)
				if err != nil {
					fmt.Println(err)
				} else if err := printThreads(r); err != nil {
					return err
				}
				continue
			}
			var parent int64
			if strings.HasPrefix(input, "/") {
				cmd, rest, _ := strings.Cut(input, " ")
				id, body, _ := strings.Cut(strings.TrimSpace(rest), " ")
				n, err := strconv.ParseInt(id, 10, 64)
				if err != nil || n <= 0 || (cmd != "/reply" && cmd != "/thread") {
					fmt.Println("Use /reply ID text, /thread ID, /threads or /quit.")
					continue
				}
				if cmd == "/thread" {
					r, err := c.call(fmt.Sprintf("threads/%d", n), nil)
					if err != nil {
						fmt.Println(err)
						continue
					}
					if r.More {
						fmt.Println("Showing the latest 60 replies. Open the browser or page /v1/threads/ID for earlier replies.")
					}
					printMessage(r.Root)
					for _, m := range r.Messages {
						printMessage(m)
					}
					continue
				}
				parent = n
				input = strings.TrimSpace(body)
				if input == "" {
					fmt.Println("Add a reply after the thread ID.")
					continue
				}
			}
			if err := pending.submit(c, object{"text": input, "parent": parent}); err != nil {
				fmt.Println(err)
			}
		}
	}
}
