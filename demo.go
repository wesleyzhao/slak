package main

// A deterministic reviewer for rehearsals only. No external action or model.
// Every step uses the same assignment, lease, revision, and result code as real
// agents. The older worker has retained revision 1 and lease 1.
func (o *ops) demo(in input) object {
	switch in.Step {
	case "start":
		require(len(o.rows("SELECT 1 FROM tasks WHERE demo=1 AND state!='accepted'")) == 0, 409, "demo_in_progress")
		msg := o.message(0, "Does the release test actually cover a restart?", "chat", 0)
		o.event("message", 0, msg, 0)
		id := o.assign(input{Message: msg, Agent: 2, Brief: "Check restart coverage", Evidence: "A · Reload a browser tab. One draft remains."}, true)["id"].(int64)
		o.who = 2
		res := o.action(id, "claim", input{Revision: 1})
		o.who = 1
		res["message"] = msg
		return res
	case "revise", "reconnect":
		t := o.one("SELECT * FROM tasks WHERE demo=1 AND id=?", in.Task)
		if in.Step == "revise" {
			return o.action(in.Task, "revise", input{Revision: 1, Evidence: "B · Stop the server. Restart on the same disk. Expect exactly one handoff."})
		}
		require(t["revision"] == int64(2) && t["state"] == "queued", 409, "not_queued")
		o.who = 2
		func() {
			defer func() {
				v := recover()
				if p, ok := v.(problem); !ok || p.code != "stale_revision" {
					panic(problem{500, "fence_failed"})
				}
			}()
			o.action(in.Task, "result", input{Revision: 1, Lease: 1, Text: "A only reloads a browser tab."})
		}()
		o.event("stale_rejected", in.Task, 0, 1)
		r := o.action(in.Task, "claim", input{Revision: 2})
		res := o.action(in.Task, "result", input{Revision: 2, Lease: r["lease"].(int64), Text: "B covers a server restart and checks for one handoff. A only reloaded the browser. This is a fixture review, not a live restart test."})
		res["stale_rejected"] = true
		o.who = 1
		return res
	default:
		panic(problem{400, "unknown_step"})
	}
}
