package main

import (
	"net/url"
	"regexp"
	"strings"
)

var channelName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,30}[a-z0-9])?$`)

// Handles refer to stable workspace identities. Braces support names with
// spaces. Do not create a mention from the middle of an email address.
var mentionName = regexp.MustCompile(`(?:^|[^a-zA-Z0-9_@.+-])@(?:\{([a-zA-Z0-9_ -]{1,32})\}|([a-zA-Z0-9_-]+))`)

func (o *ops) recordMentions(id int64, text string) {
	for _, match := range mentionName.FindAllStringSubmatch(text, -1) {
		o.exec(`INSERT OR IGNORE INTO mentions(message,actor)
 SELECT ?,id FROM actors WHERE name=? AND revoked=0 AND role!='demo' AND id!=?`, id, match[1]+match[2], o.who)
	}
}
func (o *ops) channel(name string) string {
	if name == "" {
		name = "general"
	}
	require(len(o.rows("SELECT name FROM channels WHERE name=?", name)) == 1, 404, "unknown_channel")
	return name
}
func (o *ops) listChannels() []object {
	return o.rows(`SELECT c.name, s.actor IS NOT NULL AS subscribed
 FROM channels c LEFT JOIN subscriptions s ON s.channel=c.name AND s.actor=?
 ORDER BY c.name!='general', c.name`, o.who)
}
func (o *ops) createChannel(name string) object {
	o.owner()
	require(channelName.MatchString(name), 400, "invalid_channel_name")
	n, e := o.exec("INSERT OR IGNORE INTO channels(name) VALUES(?)", name).RowsAffected()
	check(e)
	require(n == 1, 409, "channel_exists")
	o.exec("INSERT INTO subscriptions(actor,channel) VALUES(?,?)", o.who, name)
	o.event("channel_created", 0, 0, 0)
	return object{"channel": name, "subscribed": true}
}
func (o *ops) setSubscription(in input) object {
	require(in.Channel != "" && in.Subscribed != nil, 400, "subscription_required")
	name := o.channel(in.Channel)
	if *in.Subscribed {
		o.exec("INSERT OR IGNORE INTO subscriptions(actor,channel) VALUES(?,?)", o.who, name)
	} else {
		o.exec("DELETE FROM subscriptions WHERE actor=? AND channel=?", o.who, name)
	}
	o.event("subscription_changed", 0, 0, 0)
	return object{"channel": name, "subscribed": *in.Subscribed}
}

// Keep one global ordering key. Joining the event's recorded revision (not
// today's assignee) preserves the original recipient after reassignment.
const inboxRows = `SELECT e.id AS id, 'mention' AS kind, e.at, a.name,m.channel,
 coalesce(m.parent,m.id) AS root,m.id AS message,m.body AS text,0 AS task
 FROM mentions x JOIN messages m ON m.id=x.message JOIN actors a ON a.id=m.author
 JOIN events e ON e.message=m.id AND e.kind='message'
 WHERE x.actor=?1 AND e.id>?2 AND e.id<=?3
 UNION ALL
 SELECT e.id AS id,'assigned' AS kind,e.at,a.name,m.channel,coalesce(m.parent,m.id) AS root,
 m.id AS message,t.brief AS text,t.id AS task
 FROM events e JOIN tasks t ON t.id=e.task JOIN messages m ON m.id=t.message
 JOIN revisions v ON v.task=e.task AND v.revision=e.revision JOIN actors a ON a.id=e.actor
 WHERE e.kind IN ('assigned','revise') AND (?1=1 OR v.agent=?1) AND e.id>?2 AND e.id<=?3`

func (o *ops) inboxPage(out object, before int64, limit int) {
	d := o.rows(inboxRows+" ORDER BY id DESC LIMIT ?4", o.who, 0, beforeID(before)-1, limit+1)
	out["inbox"], out["more_inbox"] = trimPage(d, limit, false)
}

// Select at most 100 global events BEFORE applying delivery preferences.
// Clients advance past scanned rows even when the projection is empty.
// Selecting a channel is a view, never an authorization boundary.
func (o *ops) events(out object, after int64, q url.Values) {
	subscribed := q.Get("feed") == "subscribed"
	require(subscribed || q.Get("feed") == "", 400, "invalid_feed")
	active := q.Get("channel")
	if active != "" || !subscribed {
		active = o.channel(active)
	}
	end := out["cursor"].(int64)
	if end > after {
		end = o.one("SELECT max(id) AS id FROM (SELECT id FROM events WHERE id>? ORDER BY id LIMIT 100)", after)["id"].(int64)
	}
	out["cursor"] = end
	ev := []object{}
	messages := []object{}
	inbox := []object{}
	if end > after {
		ev = o.rows(`SELECT e.*,coalesce(m.channel,'') AS channel FROM events e
 LEFT JOIN tasks t ON e.task=t.id
 LEFT JOIN messages m ON m.id=coalesce(nullif(e.message,0),t.message)
 LEFT JOIN revisions v ON v.task=e.task AND v.revision=e.revision
 WHERE e.id>?1 AND e.id<=?2 AND (
 m.channel IS NULL OR m.channel=?3 OR (?4 AND (
 EXISTS(SELECT 1 FROM subscriptions s WHERE s.channel=m.channel AND s.actor=?5)
 OR (e.kind='message' AND EXISTS(SELECT 1 FROM mentions x WHERE x.message=m.id AND x.actor=?5))
 OR (e.task>0 AND (?5=1 OR v.agent=?5))
 ))) ORDER BY e.id`, after, end, active, subscribed, o.who)
		if subscribed {
			inbox = o.rows(inboxRows+" ORDER BY id ASC", o.who, after, end)
		}
		if q.Get("include") == "messages" {
			// Use the same selected event IDs for bodies. Filtering a second
			// time by cursor alone would mix in other channels' messages.
			ids := []any{}
			for _, e := range ev {
				switch e["kind"] {
				case "message", "revise", "result", "block":
					ids = append(ids, e["id"])
				}
			}
			if len(ids) > 0 {
				marks := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
				messages = o.rows("SELECT "+msgColumns+msgJoin+"JOIN events e ON e.message=m.id WHERE e.id IN ("+marks+") ORDER BY e.id", ids...)
			}
		}
	}
	out["events"] = ev
	out["inbox"] = inbox
	if q.Get("include") == "messages" {
		out["messages"] = messages
	}
}
