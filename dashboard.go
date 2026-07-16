package chowkidar

import (
	"fmt"
	"html"
	"sort"
	"strings"
	"time"
)

// renderDashboard returns a dark-themed HTML page showing board state.
func renderDashboard(store *Store, staleSec float64) string {
	jobs := store.ListJobs("", true)
	agents := store.ListAgents()
	events := store.ListEvents(20)
	done := store.ListDone("", 20)

	// Sort jobs by project then resource for stable display.
	sort.Slice(jobs, func(i, j int) bool {
		if jobs[i].Project != jobs[j].Project {
			return jobs[i].Project < jobs[j].Project
		}
		return jobs[i].Resource < jobs[j].Resource
	})
	sort.Slice(agents, func(i, j int) bool {
		return agents[i].AgentID < agents[j].AgentID
	})

	projects := make(map[string]bool)
	for _, j := range jobs {
		projects[j.Project] = true
	}

	const style = `<style>
		* { box-sizing: border-box; }
		body { font-family: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace; background: #1a1a2e; color: #e0e0e0; margin: 0; padding: 2rem; }
		h1 { margin: 0 0 0.25rem; font-size: 1.75rem; color: #f5c542; }
		h2 { color: #a8d0e6; border-bottom: 1px solid #2a2a40; padding-bottom: 0.25rem; margin-top: 2rem; font-size: 1.1rem; }
		h3 { color: #888; margin: 0 0 1rem; font-weight: normal; font-size: 0.95rem; }
		table { width: 100%; border-collapse: collapse; margin-top: 0.5rem; }
		th, td { text-align: left; padding: 0.5rem; border-bottom: 1px solid #2a2a40; }
		th { color: #a8d0e6; font-weight: 600; }
		.muted { color: #888; }
		.kind { display: inline-block; padding: 0.1rem 0.4rem; border-radius: 4px; font-size: 0.8rem; font-weight: 600; text-transform: uppercase; }
		.kind-claim { background: #1e472e; color: #7ee787; }
		.kind-done { background: #1e472e; color: #7ee787; }
		.kind-release { background: #1c3a5a; color: #79c0ff; }
		.kind-expire { background: #4a1a1a; color: #ff9b9b; }
		.kind-register { background: #3a3a4a; color: #b0b0b0; }
		.kind-touch { background: #4a3b12; color: #f5c542; }
		.kind-prune { background: #5a3a1a; color: #e67e22; }
		.empty { color: #888; font-style: italic; }
		.warn { color: #f5c542; }
	</style>`

	subtitle := fmt.Sprintf("agent job board - %d projects, %d active jobs", len(projects), len(jobs))

	buf := `<!DOCTYPE html>
<html lang="en">
<head>
	<meta charset="UTF-8">
	<meta http-equiv="refresh" content="3">
	<meta name="viewport" content="width=device-width, initial-scale=1.0">
	<title>chowkidar</title>
` + style + `
</head>
<body>
	<h1>chowkidar</h1>
	<h3>` + html.EscapeString(subtitle) + `</h3>

	<h2>` + fmt.Sprintf("%d active jobs across %d projects", len(jobs), len(projects)) + `</h2>
` + renderJobsByProject(jobs, agents, staleSec) + `

	<h2>recently completed</h2>
` + renderDoneByProject(done, 20) + `

	<h2>agents</h2>
` + renderAgents(agents) + `

	<h2>recent events</h2>
` + renderEvents(events) + `
</body>
</html>`
	return buf
}

func renderJobsByProject(jobs []*Job, agents []*Agent, staleSec float64) string {
	if len(jobs) == 0 {
		return `<p class="empty">(no active jobs)</p>`
	}
	agentLabels := make(map[string]string)
	for _, a := range agents {
		agentLabels[a.AgentID] = a.SessionLabel
	}

	// Group by project.
	byProject := make(map[string][]*Job)
	for _, j := range jobs {
		byProject[j.Project] = append(byProject[j.Project], j)
	}

	// Sort project names.
	projects := make([]string, 0, len(byProject))
	for p := range byProject {
		projects = append(projects, p)
	}
	sort.Strings(projects)

	var buf strings.Builder
	for _, p := range projects {
		group := byProject[p]
		buf.WriteString(fmt.Sprintf("<h2>%s (%d active jobs)</h2>\n", html.EscapeString(p), len(group)))
		buf.WriteString(`<table>
<tr><th>Resource</th><th>Holder</th><th>PID</th><th>Claimed</th><th>Last Seen</th></tr>`)
		for _, j := range group {
			label := agentLabels[j.AgentID]
			holder := html.EscapeString(j.AgentID)
			if label != "" {
				holder += fmt.Sprintf(" <span class=\"muted\">(%s)</span>", html.EscapeString(label))
			}
			lsClass := "muted"
			if staleSec > 0 && time.Since(time.Unix(0, int64(j.LastSeen*1e9))).Seconds() > staleSec*0.75 {
				lsClass = "warn"
			}
			buf.WriteString(fmt.Sprintf("<tr><td>%s</td><td>%s</td><td>%d</td><td class=\"muted\">%s</td><td class=\"%s\">%s</td></tr>",
				html.EscapeString(j.Resource), holder, j.PID, RelTime(j.ClaimedAt), lsClass, RelTime(j.LastSeen)))
		}
		buf.WriteString(`</table>`)
	}
	return buf.String()
}

func renderDoneByProject(done []DoneTask, limit int) string {
	if len(done) == 0 {
		return `<p class="empty">(no completed tasks yet)</p>`
	}
	// Group by project.
	byProject := make(map[string][]DoneTask)
	for _, d := range done {
		byProject[d.Project] = append(byProject[d.Project], d)
	}

	// Sort project names.
	projects := make([]string, 0, len(byProject))
	for p := range byProject {
		projects = append(projects, p)
	}
	sort.Strings(projects)

	var buf strings.Builder
	for _, p := range projects {
		group := byProject[p]
		buf.WriteString(fmt.Sprintf("<h3>%s (%d completed)</h3>\n", html.EscapeString(p), len(group)))
		buf.WriteString(`<table>
<tr><th>Resource</th><th>Agent</th><th>Finished</th><th>Duration</th><th>Note</th></tr>`)
		for _, d := range group {
			buf.WriteString(fmt.Sprintf("<tr><td>%s</td><td>%s</td><td class=\"muted\">%s</td><td class=\"muted\">%s</td><td>%s</td></tr>",
				html.EscapeString(d.Resource), html.EscapeString(d.AgentID), RelTime(d.FinishedAt), FormatDuration(d.DurationSec), html.EscapeString(d.Note)))
		}
		buf.WriteString(`</table>`)
	}
	return buf.String()
}

func renderAgents(agents []*Agent) string {
	if len(agents) == 0 {
		return `<p class="empty">(no registered agents)</p>`
	}
	buf := `<table>
<tr><th>Agent</th><th>Label</th><th>Last Seen</th></tr>`
	for _, a := range agents {
		buf += fmt.Sprintf("<tr><td>%s</td><td class=\"muted\">%s</td><td class=\"muted\">%s</td></tr>",
			html.EscapeString(a.AgentID), html.EscapeString(a.SessionLabel), RelTime(a.LastSeen))
	}
	buf += `</table>`
	return buf
}

func renderEvents(events []Event) string {
	if len(events) == 0 {
		return `<p class="empty">(no events yet)</p>`
	}
	buf := `<table>
<tr><th>Time</th><th>Kind</th><th>Agent</th><th>Resource</th><th>Detail</th></tr>`
	for _, e := range events {
		cls := "kind-" + e.Kind
		buf += fmt.Sprintf("<tr><td class=\"muted\">%s</td><td><span class=\"kind %s\">%s</span></td><td>%s</td><td>%s</td><td>%s</td></tr>",
			RelTime(e.TS), cls, html.EscapeString(e.Kind), html.EscapeString(e.AgentID), html.EscapeString(e.Resource), html.EscapeString(e.Detail))
	}
	buf += `</table>`
	return buf
}

// RelTime converts a timestamp to a human-friendly relative past string.
func RelTime(ts float64) string {
	d := time.Since(time.Unix(0, int64(ts*1e9)))
	if d < 5*time.Second {
		return "just now"
	}
	if d < 90*time.Second {
		return fmt.Sprintf("%ds ago", int(d.Seconds()))
	}
	if d < 90*time.Minute {
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	}
	if d < 36*time.Hour {
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	}
	return fmt.Sprintf("%dd ago", int(d.Hours()/24))
}

// RelFuture converts a timestamp to a human-friendly remaining time string.
func RelFuture(ts float64) string {
	d := time.Until(time.Unix(0, int64(ts*1e9)))
	if d < 0 {
		return "expired"
	}
	if d < 90*time.Second {
		return fmt.Sprintf("%ds left", int(d.Seconds()))
	}
	if d < 90*time.Minute {
		return fmt.Sprintf("%dm left", int(d.Minutes()))
	}
	if d < 36*time.Hour {
		return fmt.Sprintf("%dh left", int(d.Hours()))
	}
	return fmt.Sprintf("%dd left", int(d.Hours()/24))
}

func FormatDuration(secs float64) string {
	d := time.Duration(secs * float64(time.Second))
	mins := int(d.Minutes())
	rem := int(d.Seconds()) % 60
	if mins > 0 {
		return fmt.Sprintf("%dm %ds", mins, rem)
	}
	return fmt.Sprintf("%ds", int(d.Seconds()))
}
