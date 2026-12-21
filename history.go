package main

import (
	"net/url"
	"strconv"
	"strings"
)

const msgColumns = `m.id,m.channel,m.author,a.name,coalesce(m.parent,0) AS parent,m.body AS text,m.at,m.kind,m.task`
const msgJoin = ` FROM messages m JOIN actors a ON a.id=m.author `
const rootColumns = msgColumns + `,
 (SELECT count(*) FROM messages r WHERE r.parent=m.id AND r.kind!='revision') AS reply_count,
 (SELECT max(id) FROM messages r WHERE r.parent=m.id) AS last_reply`
const taskColumns = `SELECT t.*,a.name AS assignee,m.channel,coalesce(m.parent,m.id) AS root,m.body as source_text,
  rr.body as result_text,EXISTS(SELECT 1 FROM events e WHERE e.task=t.id AND e.kind='stale_rejected') AS stale_rejected
  FROM tasks t JOIN actors a ON a.id=t.agent JOIN messages m ON m.id=t.message LEFT JOIN messages rr ON rr.id=t.result `

func cursorParam(s string) int64 {
	n, e := number(s)
	require(e == nil && n >= 0, 400, "invalid_cursor")
	return n
}
func beforeID(n int64) int64 {
	if n == 0 {
		return 1<<63 - 1
	}
	return n
}
func trimPage(d []object, limit int, asc bool) ([]object, bool) {
	more := len(d) > limit
	if more {
		d = d[:limit]
	}
	if asc {
		for i, j := 0, len(d)-1; i < j; i, j = i+1, j-1 {
			d[i], d[j] = d[j], d[i]
		}
	}
	return d, more
}
func (o *ops) room(channel string, before int64, limit int) ([]object, bool) {
	d := o.rows("SELECT "+rootColumns+msgJoin+"WHERE m.channel=? AND m.parent IS NULL AND m.id<? ORDER BY m.id DESC LIMIT ?", channel, beforeID(before), limit+1)
	return trimPage(d, limit, true)
}
func (o *ops) replies(id, before int64, limit int) ([]object, bool) {
	rows := o.rows("SELECT "+msgColumns+",v.revision AS result_revision,t.revision AS current_revision,t.state AS task_state"+msgJoin+"LEFT JOIN revisions v ON v.result=m.id LEFT JOIN tasks t ON t.id=v.task WHERE m.parent=? AND m.id<? ORDER BY m.id DESC LIMIT ?", id, beforeID(before), limit+1)
	return trimPage(rows, limit, true)
}
func (o *ops) recentThreads(channel string, before int64, limit int) ([]object, bool) {
	rows := o.rows(`SELECT root.id,root.channel,root.body AS text,last.body AS preview,last.at,last.author,a.name,last.id AS last_reply
 FROM (SELECT parent,max(id) AS recent FROM messages WHERE channel=? AND parent IS NOT NULL GROUP BY parent HAVING max(id)<? ORDER BY recent DESC LIMIT ?) z
 JOIN messages root ON root.id=z.parent JOIN messages last ON last.id=z.recent JOIN actors a ON a.id=last.author
 ORDER BY last.id DESC`, channel, beforeID(before), limit+1)
	return trimPage(rows, limit, false)
}
func (o *ops) thread(out object, id, before int64, limit int) {
	out["root"] = o.one("SELECT "+rootColumns+msgJoin+"WHERE m.id=? AND m.parent IS NULL", id)
	out["messages"], out["more"] = o.replies(id, before, limit)
}

// Filter before paginating. Browser and headless clients read the same
// rows. The work endpoint remains a separate projection for claimers.
func (o *ops) taskPage(state, agent, channel string, before int64, limit int) ([]object, bool) {
	query := taskColumns + "WHERE t.id<?"
	args := []any{beforeID(before)}
	switch state {
	case "", "all":
	case "open":
		query += " AND t.state!='accepted'"
	case "queued", "claimed", "blocked", "review", "accepted":
		query += " AND t.state=?"
		args = append(args, state)
	default:
		require(false, 400, "invalid_task_state")
	}
	if agent != "" {
		id := o.who
		if agent != "me" {
			n, err := strconv.ParseInt(agent, 10, 64)
			require(err == nil && n > 0, 400, "invalid_task_agent")
			id = n
		}
		query += " AND t.agent=?"
		args = append(args, id)
	}
	if channel != "" {
		query += " AND m.channel=?"
		args = append(args, o.channel(channel))
	}
	rows := o.rows(query+" ORDER BY t.id DESC LIMIT ?", append(args, limit+1)...)
	return trimPage(rows, limit, false)
}
func (o *ops) readPage(out object, mode string, after int64, q url.Values) {
	before := cursorParam(q.Get("before"))
	limit := int(cursorParam(q.Get("limit")))
	if limit == 0 {
		limit = 60
	}
	require(limit >= 1 && limit <= 60, 400, "limit_1_to_60")
	switch {
	case mode == "/v1/channels":
		out["channels"] = o.listChannels()
	case mode == "/v1/inbox":
		o.inboxPage(out, before, limit)
		out["more"] = out["more_inbox"]
		delete(out, "more_inbox")
	case mode == "/v1/tasks":
		out["tasks"], out["more"] = o.taskPage(q.Get("state"), q.Get("agent"), q.Get("channel"), before, limit)
	case strings.HasPrefix(mode, "/v1/tasks/"):
		id, err := strconv.ParseInt(strings.TrimPrefix(mode, "/v1/tasks/"), 10, 64)
		require(err == nil && id > 0, 404, "invalid_id")
		out["task"] = o.one(taskColumns+"WHERE t.id=?", id)
	case mode == "/v1/work":
		// Keep the ordering key and the pagination key identical. Workers
		// can filter out busy claims without losing their next wake deadline.
		cutoff := int64(1<<63 - 1)
		if q.Get("eligible") == "1" {
			cutoff = o.now
			out["next_expiry"] = o.one("SELECT coalesce(min(expiry),0) AS n FROM tasks WHERE agent=? AND state='claimed' AND expiry>?", o.who, o.now)["n"]
		}
		d := o.rows("SELECT t.id,t.agent,t.message,t.brief,t.evidence,t.revision,t.state,t.expiry,m.channel,coalesce(m.parent,m.id) AS root FROM tasks t JOIN messages m ON m.id=t.message WHERE t.agent=? AND (state='queued' OR (state='claimed' AND expiry<=?)) AND t.id>? ORDER BY t.id LIMIT ?", o.who, cutoff, cursorParam(q.Get("after_task")), limit+1)
		out["tasks"], out["more"] = trimPage(d, limit, false)
	case mode == "/v1/threads":
		out["threads"], out["more"] = o.recentThreads(o.channel(q.Get("channel")), before, limit)
	case mode == "/v1/messages":
		out["messages"], out["more"] = o.room(o.channel(q.Get("channel")), before, limit)
	case strings.HasPrefix(mode, "/v1/threads/"):
		id, e := strconv.ParseInt(strings.TrimPrefix(mode, "/v1/threads/"), 10, 64)
		require(e == nil && id > 0, 400, "bad_thread")
		o.thread(out, id, before, limit)
		if c := q.Get("channel"); c != "" {
			require(out["root"].(object)["channel"] == c, 409, "thread_channel_mismatch")
		}
	case mode == "/v1/state":
		o.statePage(out, q, before, limit)
	case mode == "/v1/events":
		o.events(out, after, q)
	default:
		panic(problem{404, "unknown_path"})
	}
}
func (o *ops) statePage(out object, q url.Values, before int64, limit int) {
	channel := o.channel(q.Get("channel"))
	out["channel"] = channel
	out["channels"] = o.listChannels()
	o.inboxPage(out, cursorParam(q.Get("inbox_before")), limit)
	out["roots"], out["more"] = o.room(channel, before, limit)
	out["agents"] = o.rows("SELECT id,name,role,revoked FROM actors ORDER BY id")
	out["latest_root"] = o.one("SELECT coalesce(max(id),0) AS n FROM messages WHERE parent IS NULL AND channel=?", channel)["n"]
	out["latest_reply"] = o.one("SELECT coalesce(max(id),0) AS n FROM messages WHERE parent IS NOT NULL AND channel=?", channel)["n"]
	out["open_count"] = o.one("SELECT count(*) AS n FROM tasks WHERE state!='accepted'")["n"]
	out["tasks"], out["more_tasks"] = o.taskPage(q.Get("task_state"), q.Get("task_agent"), "", cursorParam(q.Get("task_before")), limit)
	out["demo"] = o.rows(taskColumns + "WHERE t.demo=1 ORDER BY t.id DESC LIMIT 1")
	if q.Get("room") != "1" {
		// Retain the v1 shape for small rooms without returning the entire archive.
		out["messages"], out["more_recent"] = trimPage(o.rows("SELECT "+msgColumns+msgJoin+"WHERE m.channel=? ORDER BY m.id DESC LIMIT ?", channel, limit+1), limit, true)
		out["events"] = o.rows("SELECT * FROM (SELECT * FROM events ORDER BY id DESC LIMIT 100) ORDER BY id")
		out["revisions"] = o.rows("SELECT * FROM (SELECT * FROM revisions ORDER BY task DESC,revision DESC LIMIT 60) ORDER BY task,revision")
		out["decisions"] = o.rows("SELECT * FROM decisions ORDER BY at DESC LIMIT 60")
	}
	if q.Has("threads_before") {
		out["threads"], out["more_threads"] = o.recentThreads(channel, cursorParam(q.Get("threads_before")), limit)
	}
	if id := cursorParam(q.Get("thread")); id != 0 {
		detail := object{}
		o.thread(detail, id, cursorParam(q.Get("reply_before")), limit)
		require(detail["root"].(object)["channel"] == channel, 409, "thread_channel_mismatch")
		tasks, more := trimPage(o.rows(taskColumns+"WHERE (t.message=? OR t.message IN (SELECT id FROM messages WHERE parent=?)) AND t.id<? ORDER BY t.id DESC LIMIT ?", id, id, beforeID(cursorParam(q.Get("detail_before"))), limit+1), limit, false)
		for _, t := range tasks {
			if t["revision"].(int64) > 1 {
				t["prior"] = o.rows("SELECT revision,evidence FROM revisions WHERE task=? AND revision<? ORDER BY revision DESC LIMIT 5", t["id"], t["revision"])
			}
		}
		detail["tasks"] = tasks
		detail["more_tasks"] = more
		out["detail"] = detail
	}
}
