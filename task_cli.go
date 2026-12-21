package main

import (
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
)

type cliTask struct {
	ID, Agent, Message, Root, Revision, Lease, Expiry int64
	State, Assignee, Brief, Evidence, Channel         string
	ResultText                                        string `json:"result_text"`
}

// Parse only explicit positive integers. Keep whitespace in the actual
// result intact rather than splitting and rejoining the whole command.
func taskNumber(arg string) (int64, string) {
	head, rest, _ := strings.Cut(strings.TrimSpace(arg), " ")
	n, err := strconv.ParseUint(head, 10, 63)
	if err != nil {
		return 0, ""
	}
	return int64(n), strings.TrimSpace(rest)
}

func (c *adapter) taskCommand(w io.Writer, p *pendingSend, cmd, arg string) error {
	if cmd == "/tasks" {
		state := strings.TrimSpace(arg)
		switch state {
		case "":
			state = "open"
		case "open", "queued", "claimed", "blocked", "review", "accepted", "all":
		default:
			return errors.New("use /tasks [open|queued|claimed|blocked|review|accepted|all]")
		}
		r, err := c.call("tasks?agent=me&state="+state, nil)
		if err != nil {
			return err
		}
		fmt.Fprintf(w, "My tasks · %s · all channels\n", state)
		if len(r.Tasks) == 0 {
			fmt.Fprintln(w, "No matching tasks.")
		}
		for _, t := range r.Tasks {
			if err := t.show(w, r); err != nil {
				return err
			}
		}
		if r.More {
			fmt.Fprintln(w, "More tasks available in the browser or via /v1/tasks.")
		}
		return nil
	}
	id, rest := taskNumber(arg)
	path := fmt.Sprintf("tasks/%d", id)
	if cmd == "/task" {
		if id == 0 || rest != "" {
			return errors.New("use /task ID")
		}
		r, err := c.call(path, nil)
		if err != nil {
			return err
		}
		if r.Task.ID != id {
			return errors.New("missing task detail")
		}
		return r.Task.show(w, r)
	}
	revision, tail := taskNumber(rest)
	body := object{"revision": revision}
	switch cmd {
	case "/claim":
		if id == 0 || revision == 0 || tail != "" {
			return errors.New("use /claim ID REV")
		}
	case "/block", "/result":
		lease, text := taskNumber(tail)
		if id == 0 || revision == 0 || lease == 0 || text == "" {
			return fmt.Errorf("use %s ID REV LEASE text", cmd)
		}
		body["lease"], body["text"] = lease, text
	default:
		return errors.New("unknown task command")
	}
	if err := p.write(c, w, path+cmd, body); err != nil {
		return fmt.Errorf("%w · check /task %d", err, id)
	}
	return nil
}

func (t cliTask) label() string {
	text := fmt.Sprintf("Task #%d · %s · v%d", t.ID, t.State, t.Revision)
	if t.State == "claimed" {
		text += fmt.Sprintf(" · lease %d · expires %s", t.Lease, time.Unix(t.Expiry, 0).UTC().Format(time.RFC3339))
	}
	return text
}

func (t cliTask) finishHint() string {
	return fmt.Sprintf("/result %d %d %d text · /block %d %d %d reason", t.ID, t.Revision, t.Lease, t.ID, t.Revision, t.Lease)
}

func (t cliTask) show(w io.Writer, r response) error {
	text := fmt.Sprintf("%s · #%s · /thread %d · source #%d · %s\n  Brief %q · Evidence %q", t.label(), t.Channel, t.Root, t.Message, t.Assignee, t.Brief, t.Evidence)
	if t.ResultText != "" {
		text += fmt.Sprintf("\n  Result %q", t.ResultText)
	}
	if t.Agent == r.Me {
		switch {
		case t.State == "queued" || t.State == "claimed" && t.Expiry <= r.Now:
			text += fmt.Sprintf("\n  /claim %d %d", t.ID, t.Revision)
		case t.State == "claimed":
			text += "\n  " + t.finishHint()
		case t.State == "review":
			text += "\n  Awaiting human review."
		case t.State == "blocked":
			text += "\n  Awaiting owner revision."
		}
	}
	_, err := fmt.Fprintln(w, text)
	return err
}

// A receipt confirms a past write. It may have been superseded while
// disconnected, so never infer current permission to act from a retry.
func writeTaskReceipt(w io.Writer, r response, retry bool) error {
	t := cliTask{ID: r.ID, State: r.State, Revision: r.Revision, Lease: r.Lease, Expiry: r.Expiry}
	text := t.label()
	if retry {
		text = fmt.Sprintf("Receipt · %s · check /task %d for current state", text, t.ID)
	} else if t.State == "claimed" {
		text += "\n  " + t.finishHint()
	} else {
		text += fmt.Sprintf(" · /task %d", t.ID)
	}
	_, err := fmt.Fprintln(w, text)
	return err
}
