package notifychannel

import (
	"encoding/json"
	"strings"
	"time"
)

// Message is one notification.
type Message struct {
	Title string
	Text  string
	// Level is "info", "warning" or "alarm" (internal/notices).
	Level string
	Topic string
	// Time is when it happened, which can be long before it is sent.
	Time time.Time
	// OnCall is who has to act, if that is known.
	OnCall *Contact
}

// Contact is how to reach a person.
type Contact struct {
	Name  string `json:"name"`
	Email string `json:"email,omitempty"`
	Phone string `json:"phone,omitempty"`
}

const (
	// maxText bounds the text of one message, and maxTogether what goes into
	// one card: Teams takes 28 KB.
	maxText     = 2000
	maxTitle    = 150 // Slack takes no longer header
	maxTogether = 8000
	// lateAfter is from when on a card says when the message was meant.
	lateAfter = time.Minute
)

type object = map[string]any

func clip(text string, most int) string {
	if r := []rune(text); len(r) > most {
		return string(r[:most-1]) + "…"
	}
	return text
}

// lines are what stands below the title.
func (m Message) lines(now time.Time) []string {
	var lines []string
	for _, line := range strings.Split(clip(strings.TrimSpace(m.Text), maxText), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			lines = append(lines, line)
		}
	}
	if m.OnCall != nil && m.OnCall.Name != "" {
		line := "On call: " + m.OnCall.Name
		if m.OnCall.Phone != "" {
			line += ", " + m.OnCall.Phone
		}
		lines = append(lines, clip(line, 300))
	}
	if now.Sub(m.Time) > lateAfter {
		lines = append(lines, "Sent late, from "+m.Time.Local().Format("2006-01-02 15:04"))
	}
	return lines
}

// teamsCard is an Adaptive Card as the webhook of a Teams workflow takes it.
// It uses RichTextBlock, because a TextBlock would read links and formats
// out of a text that may come from anywhere.
func teamsCard(list []Message, link string, now time.Time) ([]byte, error) {
	color := map[string]string{"alarm": "Attention", "warning": "Warning"}
	body := []any{}
	for i, m := range list {
		first := true
		add := func(run object) {
			block := object{"type": "RichTextBlock", "inlines": []any{run}}
			if first && i > 0 {
				block["separator"], block["spacing"] = true, "Medium"
			} else if !first {
				block["spacing"] = "Small"
			}
			first = false
			body = append(body, block)
		}
		if title := clip(m.Title, maxTitle); title != "" {
			run := object{"type": "TextRun", "text": title, "weight": "Bolder", "size": "Medium"}
			if c := color[m.Level]; c != "" {
				run["color"] = c
			}
			add(run)
		}
		for _, line := range m.lines(now) {
			run := object{"type": "TextRun", "text": line}
			if c := color[m.Level]; c != "" && first {
				run["color"] = c
			}
			add(run)
		}
	}
	card := object{"$schema": "http://adaptivecards.io/schemas/adaptive-card.json", "type": "AdaptiveCard", "version": "1.2", "body": body}
	if link != "" {
		card["actions"] = []any{object{"type": "Action.OpenUrl", "title": "Open", "url": link}}
	}
	return json.Marshal(object{"type": "message", "attachments": []any{
		object{"contentType": "application/vnd.microsoft.card.adaptive", "contentUrl": nil, "content": card},
	}})
}

var (
	slackEscapes = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")
	slackMarks   = map[string]string{"alarm": "🔴 ", "warning": "🟠 "}
)

// slackMessage has blocks of plain text, and "text" for the notification of
// the phone, where three characters have a meaning.
func slackMessage(list []Message, link string, now time.Time) ([]byte, error) {
	var blocks []any
	var short []string
	plain := func(text string) object { return object{"type": "plain_text", "text": text, "emoji": false} }
	for i, m := range list {
		if i > 0 {
			blocks = append(blocks, object{"type": "divider"})
		}
		lines, mark := m.lines(now), slackMarks[m.Level]
		all := strings.Join(lines, "\n")
		brief := clip(strings.TrimSpace(m.Text), 300)
		if m.Title != "" {
			blocks = append(blocks, object{"type": "header", "text": plain(clip(mark+m.Title, maxTitle))})
			brief = strings.TrimSuffix(m.Title+": "+brief, ": ")
		} else {
			all = mark + all
		}
		if strings.TrimSpace(all) != "" {
			blocks = append(blocks, object{"type": "section", "text": plain(all)})
		}
		short = append(short, mark+brief)
	}
	if link != "" {
		// Not a button: Slack wants an app behind each.
		blocks = append(blocks, object{"type": "section", "text": object{"type": "mrkdwn", "text": "<" + slackEscapes.Replace(link) + "|Open>"}})
	}
	return json.Marshal(object{"text": slackEscapes.Replace(strings.Join(short, "\n")), "blocks": blocks})
}

// plainMessage is what a webhook of one's own gets.
func plainMessage(m Message, link string) ([]byte, error) {
	out := object{"title": m.Title, "text": m.Text, "level": m.Level, "topic": m.Topic, "time": m.Time.UTC().Format("2006-01-02T15:04:05.000Z")}
	if m.OnCall != nil {
		out["onCall"] = m.OnCall
	}
	if link != "" {
		out["link"] = link
	}
	return json.Marshal(out)
}
