package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type lineMessage struct {
	ID, Parent, Author  int64
	Name, Text, Channel string
}

type chatEvent struct {
	ID, Message int64
	Kind        string
}

type chatNotice struct {
	ID, Root, Message, Task   int64
	Kind, Channel, Name, Text string
}

func writeMessage(w io.Writer, m lineMessage) error {
	var err error
	if m.Parent == 0 {
		_, err = fmt.Fprintf(w, "#%s · #%d · %s: %q\n", m.Channel, m.ID, m.Name, m.Text)
	} else {
		_, err = fmt.Fprintf(w, "#%s · #%d ↳ #%d · %s: %q\n", m.Channel, m.ID, m.Parent, m.Name, m.Text)
	}
	return err
}

func writeNotice(w io.Writer, n chatNotice) error {
	var err error
	if n.Kind == "assigned" {
		_, err = fmt.Fprintf(w, "#%s · assigned task #%d · /thread %d · %q\n", n.Channel, n.Task, n.Root, n.Text)
	} else {
		_, err = fmt.Fprintf(w, "#%s · mention #%d · /thread %d · %s: %q\n", n.Channel, n.Message, n.Root, n.Name, n.Text)
	}
	return err
}

// Use event order, not the order of either projection. A mention or
// revision may also be a chat message. Present it only once.
func writeBatch(w io.Writer, batch response) error {
	messages := make(map[int64]lineMessage, len(batch.Messages))
	for _, m := range batch.Messages {
		messages[m.ID] = m
	}
	notices := make(map[int64]chatNotice, len(batch.Inbox))
	for _, n := range batch.Inbox {
		notices[n.ID] = n
	}
	for _, e := range batch.Events {
		m, hasText := messages[e.Message]
		n, directed := notices[e.ID]
		// A claim, assignment or acceptance may reference existing text.
		switch e.Kind {
		case "message", "result", "block", "revise":
			if !hasText {
				return fmt.Errorf("incomplete message batch at event %d", e.ID)
			}
			if !directed {
				if err := writeMessage(w, m); err != nil {
					return err
				}
			} else if e.Kind == "revise" {
				n.Text += " · " + m.Text
			}
		}
		if directed {
			if err := writeNotice(w, n); err != nil {
				return err
			}
		}
	}
	return nil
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
		if err := writeMessage(os.Stdout, lineMessage{ID: t.LastReply, Parent: t.ID, Name: t.Name, Text: t.Preview, Channel: t.Channel}); err != nil {
			return err
		}
	}
	return nil
}
func (c *adapter) follow(p checkpoint, path string) error {
	delay := time.Second
	for {
		ev, err := c.call(fmt.Sprintf("events?generation=%s&after=%d&wait=20&include=messages&feed=subscribed&channel=%s", url.QueryEscape(p.Generation), p.Cursor, url.QueryEscape(c.channel)), nil)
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
		if err := writeBatch(os.Stdout, ev); err != nil {
			return err
		}
		p.Cursor = ev.Cursor
		if err = p.save(path); err != nil {
			return err
		}
	}
}

// A receipt belongs to an actor and key. Keep the one pending write in
// memory so its path and exact body still match the fingerprint on retry.
type pendingSend struct {
	path, key string
	body      []byte
}

func (p *pendingSend) submit(c *adapter, message object) error {
	return p.write(c, os.Stdout, "messages", message)
}

func (p *pendingSend) write(c *adapter, w io.Writer, path string, data object) error {
	retry := data == nil
	if !retry {
		if p.body != nil {
			return errors.New("use /retry or /discard before another write")
		}
		body, err := json.Marshal(data)
		if err != nil {
			return err
		}
		*p = pendingSend{path: path, key: secret(), body: body}
	} else if p.body == nil {
		return errors.New("no unconfirmed write")
	}
	path = p.path
	res, err := c.request(path, p.body, p.key)
	confirmed := res.ID > 0
	if path == "subscriptions" {
		confirmed = res.Channel != "" && res.Subscribed != nil
	} else if strings.HasPrefix(path, "tasks/") {
		confirmed = confirmed && res.State != "" && res.Revision > 0
		if strings.HasSuffix(path, "/claim") {
			confirmed = confirmed && res.Lease > 0 && res.Expiry > 0
		}
	}
	if errors.Is(err, errOffline) || (err == nil && !confirmed) {
		return fmt.Errorf("%s unconfirmed · /retry or /discard before quitting", path)
	}
	*p = pendingSend{}
	if err != nil {
		return err
	}
	switch path {
	case "messages":
		if retry {
			fmt.Fprintln(w, "Send confirmed.")
		}
	case "subscriptions":
		if *res.Subscribed {
			fmt.Fprintf(w, "Subscribed to #%s.\n", res.Channel)
		} else {
			fmt.Fprintf(w, "Unsubscribed from #%s.\n", res.Channel)
			if res.Channel == c.channel {
				fmt.Fprintln(w, "The active channel stays visible until you change -channel.")
			}
		}
	default:
		return writeTaskReceipt(w, res, retry)
	}
	return nil
}

func (c *adapter) resume(path string) (checkpoint, error) {
	var p checkpoint
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		// Fetch previews and roots at one cursor. Two different snapshots
		// could show a just-arrived reply here and again during replay.
		s, e := c.call("state?room=1&threads_before=0&limit=20&channel="+url.QueryEscape(c.channel), nil)
		if e != nil {
			return p, e
		}
		p = checkpoint{s.Generation, s.Cursor}
		fmt.Printf("Latest posts in #%s\n", c.channel)
		for _, m := range s.Roots {
			if err := writeMessage(os.Stdout, m); err != nil {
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
	s, err := c.call("messages?limit=1&channel="+url.QueryEscape(c.channel), nil)
	if err != nil {
		return p, err
	}
	if json.Unmarshal(b, &p) != nil || p.Generation != s.Generation || p.Cursor < 0 || p.Cursor > s.Cursor {
		return p, errors.New("invalid or unrelated chat cursor; move the .cursor file aside to start from recent posts")
	}
	fmt.Printf("Resuming after event %d. /threads for recent replies.\n", p.Cursor)
	return p, nil
}

func (c *adapter) channelCommand(p *pendingSend, cmd, arg string) error {
	switch cmd {
	case "/subscribe", "/unsubscribe":
		name := strings.TrimPrefix(strings.TrimSpace(arg), "#")
		if name == "" {
			return fmt.Errorf("use %s NAME", cmd)
		}
		return p.write(c, os.Stdout, "subscriptions", object{"channel": name, "subscribed": cmd == "/subscribe"})
	case "/channels":
		r, err := c.call("channels", nil)
		if err != nil {
			return err
		}
		fmt.Println("Workspace-visible channels · select with -channel NAME")
		for _, ch := range r.Channels {
			labels := ""
			if ch.Name == c.channel {
				labels += " · active"
			}
			if ch.Subscribed != 0 {
				labels += " · subscribed"
			}
			fmt.Printf("#%s%s\n", ch.Name, labels)
		}
	case "/inbox":
		r, err := c.call("inbox", nil)
		if err != nil {
			return err
		}
		fmt.Println("Recent mentions and assignments · all channels · newest first")
		if len(r.Inbox) == 0 {
			fmt.Println("No mentions or assignments yet.")
		}
		for _, n := range r.Inbox {
			if err := writeNotice(os.Stdout, n); err != nil {
				return err
			}
		}
	case "/recent":
		r, err := c.call("messages?limit=20&channel="+url.QueryEscape(c.channel), nil)
		if err != nil {
			return err
		}
		fmt.Printf("Latest posts in #%s\n", c.channel)
		for _, m := range r.Messages {
			if err := writeMessage(os.Stdout, m); err != nil {
				return err
			}
		}
	case "/threads":
		r, err := c.call("threads?limit=20&channel="+url.QueryEscape(c.channel), nil)
		if err != nil {
			return err
		}
		return printThreads(r)
	}
	return nil
}

func (c *adapter) chat(reader *bufio.Reader, path string) error {
	p, err := c.resume(path)
	if err != nil {
		return err
	}
	fmt.Printf("Chat · post to #%s · following active and subscribed channels · workspace-visible\n", c.channel)
	fmt.Println("/channels · /subscribe NAME · /unsubscribe NAME · /inbox · /recent")
	fmt.Println("/reply ID text · /thread ID · /threads · /retry · /discard · /quit")
	fmt.Println("/tasks [state] · /task ID · /claim ID REV · /block or /result ID REV LEASE text")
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
					return errors.New("unconfirmed write forgotten on exit; check current state before retrying")
				}
				return nil
			}
			if input == "" {
				continue
			}
			if input == "/retry" {
				if err := pending.submit(c, nil); err != nil {
					fmt.Println(err)
				}
				continue
			}
			if input == "/discard" {
				pending = pendingSend{}
				fmt.Println("Retry cleared. Recorded changes are preserved.")
				continue
			}
			var parent int64
			if strings.HasPrefix(input, "/") {
				cmd, rest, _ := strings.Cut(input, " ")
				switch cmd {
				case "/subscribe", "/unsubscribe", "/channels", "/inbox", "/recent", "/threads":
					if err := c.channelCommand(&pending, cmd, rest); err != nil {
						fmt.Println(err)
					}
					continue
				case "/tasks", "/task", "/claim", "/block", "/result":
					if err := c.taskCommand(os.Stdout, &pending, cmd, rest); err != nil {
						fmt.Println(err)
					}
					continue
				}
				id, body, _ := strings.Cut(strings.TrimSpace(rest), " ")
				n, err := strconv.ParseInt(id, 10, 64)
				if err != nil || n <= 0 || (cmd != "/reply" && cmd != "/thread") {
					fmt.Println("Use /reply ID text, /thread ID, /threads, /tasks, /task ID or /quit.")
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
					if err := writeMessage(os.Stdout, r.Root); err != nil {
						return err
					}
					for _, m := range r.Messages {
						if err := writeMessage(os.Stdout, m); err != nil {
							return err
						}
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
			message := object{"text": input, "parent": parent}
			if parent == 0 {
				message["channel"] = c.channel
			}
			if err := pending.submit(c, message); err != nil {
				fmt.Println(err)
			}
		}
	}
}
