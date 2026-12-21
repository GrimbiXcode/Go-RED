package emailin

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"time"

	"github.com/emersion/go-message"
	_ "github.com/emersion/go-message/charset" // mail in other encodings than UTF-8
	"github.com/emersion/go-message/mail"
	"golang.org/x/net/html"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// ParseMail turns a mail into the properties of a message.
func ParseMail(raw []byte) (registry.Msg, error) {
	r, err := mail.CreateReader(bytes.NewReader(raw))
	if err != nil && !message.IsUnknownCharset(err) {
		return nil, err
	}
	defer r.Close()

	header := map[string]any{}
	for fields := r.Header.Fields(); fields.Next(); {
		value, err := fields.Text()
		if err != nil {
			value = fields.Value()
		}
		name := strings.ToLower(fields.Key())
		switch before := header[name].(type) {
		case nil:
			header[name] = value
		case []any:
			header[name] = append(before, value)
		default:
			header[name] = []any{before, value}
		}
	}
	msg := registry.Msg{"header": header, "topic": header["subject"]}
	for _, name := range []string{"to", "cc", "bcc"} {
		if header[name] != nil {
			msg[name] = header[name]
		}
	}
	if from, err := r.Header.AddressList("From"); err == nil && len(from) > 0 {
		msg["from"] = from[0].Address
	} else {
		msg["from"] = header["from"]
	}
	if date, err := r.Header.Date(); err == nil && !date.IsZero() {
		msg["date"] = date.UTC().Format("2006-01-02T15:04:05.000Z")
	} else {
		msg["date"] = time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
	}

	var text, markup []string
	attachments := []any{}
	for {
		part, err := r.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil && !message.IsUnknownCharset(err) && !message.IsUnknownEncoding(err) {
			return nil, err
		}
		content, err := io.ReadAll(part.Body)
		if err != nil {
			return nil, err
		}
		switch h := part.Header.(type) {
		case *mail.InlineHeader:
			contentType, params, _ := h.ContentType()
			_, disposition, _ := h.ContentDisposition()
			name := disposition["filename"]
			if name == "" {
				name = params["name"]
			}
			switch {
			case name == "" && (contentType == "text/plain" || contentType == ""):
				text = append(text, string(content))
			case name == "" && contentType == "text/html":
				markup = append(markup, string(content))
			default:
				attachments = append(attachments, attachment(name, contentType, h.Get("Content-Id"), content))
			}
		case *mail.AttachmentHeader:
			contentType, _, _ := h.ContentType()
			name, _ := h.Filename()
			attachments = append(attachments, attachment(name, contentType, h.Get("Content-Id"), content))
		}
	}
	msg["attachments"] = attachments
	if len(markup) > 0 {
		msg["html"] = strings.Join(markup, "\n")
		if len(text) == 0 {
			text = []string{plainText(strings.Join(markup, "\n"))}
		}
	}
	msg["payload"] = strings.Join(text, "\n")
	return msg, nil
}

func attachment(name, contentType, cid string, content []byte) map[string]any {
	a := map[string]any{"filename": name, "contentType": contentType, "content": content, "size": float64(len(content))}
	if cid != "" {
		a["cid"] = strings.Trim(cid, "<> ")
	}
	return a
}

// plainText is the readable text of an HTML mail that has no text part.
func plainText(markup string) string {
	var b strings.Builder
	z := html.NewTokenizer(strings.NewReader(markup))
	hidden := 0
	for {
		switch z.Next() {
		case html.ErrorToken:
			var lines []string
			for _, line := range strings.Split(b.String(), "\n") {
				if line = strings.Join(strings.Fields(line), " "); line != "" {
					lines = append(lines, line)
				}
			}
			return strings.Join(lines, "\n")
		case html.TextToken:
			if hidden == 0 {
				b.WriteString(strings.ReplaceAll(string(z.Text()), "\n", " "))
			}
		case html.StartTagToken, html.EndTagToken, html.SelfClosingTagToken:
			token := z.Token()
			switch token.Data {
			case "style", "script", "title":
				if token.Type == html.StartTagToken {
					hidden++
				} else if token.Type == html.EndTagToken && hidden > 0 {
					hidden--
				}
			case "br", "p", "div", "tr", "li", "h1", "h2", "h3", "h4", "h5", "h6", "table", "blockquote":
				b.WriteByte('\n')
			}
		}
	}
}
